package router

import (
	"time"

	"github.com/hewenyu/xiaoai/internal/openrouter"
)

type ActiveModel struct {
	Alias    string
	Protocol Protocol
}

type PoolEntry struct {
	Rank                 int
	Candidate            Candidate
	ClosingInSec         *int
	CoolingDown          bool
	CooldownRemainingSec int
}

type PoolView struct {
	Alias          string
	Protocol       Protocol
	PriceMode      openrouter.PriceMode
	Enabled        bool
	ScheduleActive bool
	ConfigError    string
	Entries        []PoolEntry
	Rejected       []RejectedEndpoint
	FetchErrors    []ModelFetchError
}

type LiveView struct {
	CompiledAt time.Time
	NextWake   *time.Time
	Pools      []PoolView
}

func (s *Snapshot) NextWake() (time.Time, bool) { return s.nextWake, s.hasWake }

func (r *Router) ActiveModels(now time.Time) []ActiveModel {
	snap := r.snapshot.Load()
	if snap == nil {
		return nil
	}
	var active []ActiveModel
	for _, alias := range snap.aliases {
		g := snap.groups[alias]
		if g.configError != "" || !g.config.Enabled || !g.schedule.activeThrough(now) {
			continue
		}
		for i := range g.candidates {
			if _, cooling := r.cooldowns.remaining(g.candidates[i].Key, now); !cooling {
				active = append(active, ActiveModel{Alias: alias, Protocol: g.config.Protocol})
				break
			}
		}
	}
	return active
}

func (r *Router) LivePools(now time.Time) LiveView {
	snap := r.snapshot.Load()
	if snap == nil {
		return LiveView{}
	}
	view := LiveView{CompiledAt: snap.compiledAt, Pools: make([]PoolView, 0, len(snap.aliases))}
	if snap.hasWake {
		wake := snap.nextWake
		view.NextWake = &wake
	}
	for _, alias := range snap.aliases {
		g := snap.groups[alias]
		pool := PoolView{
			Alias:       alias,
			Protocol:    g.config.Protocol,
			PriceMode:   g.config.PriceMode,
			Enabled:     g.config.Enabled,
			ConfigError: g.configError,
			Rejected:    append([]RejectedEndpoint(nil), g.rejected...),
			FetchErrors: append([]ModelFetchError(nil), g.fetchErrors...),
		}
		if g.configError == "" {
			pool.ScheduleActive = g.schedule.activeThrough(now)
			pool.Entries = g.poolEntries(now, r.cooldowns)
		}
		view.Pools = append(view.Pools, pool)
	}
	return view
}

func (g *groupSnapshot) poolEntries(now time.Time, cooldowns *CooldownPool) []PoolEntry {
	remaining := make(map[EndpointKey]time.Duration)
	var cooling []Candidate
	for i := range g.candidates {
		if left, ok := cooldowns.remaining(g.candidates[i].Key, now); ok {
			remaining[g.candidates[i].Key] = left
			cooling = append(cooling, g.candidates[i])
		}
	}
	live := g.ladder(now, RouteRequest{}, func(key EndpointKey) bool { return remaining[key] > 0 })
	entries := make([]PoolEntry, 0, len(live)+len(cooling))
	for i, c := range live {
		entries = append(entries, g.poolEntry(now, i+1, c, 0))
	}
	for _, c := range clusterSort(cooling) {
		entries = append(entries, g.poolEntry(now, 0, c, remaining[c.Key]))
	}
	return entries
}

func (g *groupSnapshot) poolEntry(now time.Time, rank int, c Candidate, cooldown time.Duration) PoolEntry {
	entry := PoolEntry{
		Rank:                 rank,
		Candidate:            c,
		CoolingDown:          cooldown > 0,
		CooldownRemainingSec: ceilSeconds(cooldown),
	}
	if c.hasHike {
		closing := openrouter.ClosingInSec(c.hikeAt, now, g.schedule.grace)
		entry.ClosingInSec = &closing
	}
	return entry
}
