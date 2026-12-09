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
	CooldownReason       string
}

type PoolView struct {
	GroupID        int64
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
	CompiledAt      time.Time
	NextWake        *time.Time
	NextPollAt      time.Time
	PollIntervalSec int
	Pools           []PoolView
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
			if !r.cooldowns.IsCoolingDown(g.candidates[i].Key, now) {
				active = append(active, ActiveModel{Alias: alias, Protocol: g.config.Protocol})
				break
			}
		}
	}
	return active
}

func (r *Router) LivePools(now time.Time) LiveView {
	view := LiveView{NextPollAt: r.scheduledPoll()}
	snap := r.snapshot.Load()
	if snap == nil {
		return view
	}
	view.CompiledAt = snap.compiledAt
	view.PollIntervalSec = int(snap.global.pollInterval() / time.Second)
	view.Pools = make([]PoolView, 0, len(snap.aliases))
	if snap.hasWake {
		wake := snap.nextWake
		view.NextWake = &wake
	}
	for _, alias := range snap.aliases {
		g := snap.groups[alias]
		pool := PoolView{
			GroupID:     g.config.ID,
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
	active := make(map[EndpointKey]cooldown)
	var cooling []Candidate
	for i := range g.candidates {
		if entry, ok := cooldowns.active(g.candidates[i].Key, now); ok {
			active[g.candidates[i].Key] = entry
			cooling = append(cooling, g.candidates[i])
		}
	}
	live := g.ladder(now, RouteRequest{}, func(key EndpointKey) bool {
		_, ok := active[key]
		return ok
	})
	entries := make([]PoolEntry, 0, len(live)+len(cooling))
	for i, c := range live {
		entries = append(entries, g.poolEntry(now, i+1, c))
	}
	for _, c := range clusterSort(cooling) {
		entry := g.poolEntry(now, 0, c)
		entry.CoolingDown = true
		entry.CooldownRemainingSec = ceilSeconds(active[c.Key].until.Sub(now))
		entry.CooldownReason = active[c.Key].reason
		entries = append(entries, entry)
	}
	return entries
}

func (g *groupSnapshot) poolEntry(now time.Time, rank int, c Candidate) PoolEntry {
	entry := PoolEntry{Rank: rank, Candidate: c}
	if c.hasHike {
		closing := openrouter.ClosingInSec(c.hikeAt, now, g.schedule.grace)
		entry.ClosingInSec = &closing
	}
	return entry
}
