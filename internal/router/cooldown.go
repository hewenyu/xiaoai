package router

import (
	"slices"
	"sync"
	"time"
)

type CooldownEntry struct {
	Key          EndpointKey
	Until        time.Time
	RemainingSec int
	Reason       string
}

type cooldown struct {
	until  time.Time
	reason string
}

type CooldownPool struct {
	mu      sync.RWMutex
	entries map[EndpointKey]cooldown
}

func NewCooldownPool() *CooldownPool {
	return &CooldownPool{entries: make(map[EndpointKey]cooldown)}
}

func (p *CooldownPool) MarkCooldown(key EndpointKey, now time.Time, d time.Duration, reason string) {
	if d <= 0 {
		return
	}
	until := now.Add(d)
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, entry := range p.entries {
		if !entry.until.After(now) {
			delete(p.entries, k)
		}
	}
	if until.After(p.entries[key].until) {
		p.entries[key] = cooldown{until: until, reason: detachedPrefix(reason, maxAuditFieldLen)}
	}
}

func (p *CooldownPool) IsCoolingDown(key EndpointKey, now time.Time) bool {
	_, cooling := p.active(key, now)
	return cooling
}

func (p *CooldownPool) active(key EndpointKey, now time.Time) (cooldown, bool) {
	p.mu.RLock()
	entry, ok := p.entries[key]
	p.mu.RUnlock()
	if !ok || !entry.until.After(now) {
		return cooldown{}, false
	}
	return entry, true
}

func (p *CooldownPool) ClearCooldown(key EndpointKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.entries[key]
	delete(p.entries, key)
	return ok
}

func (p *CooldownPool) ListCooldowns(now time.Time) []CooldownEntry {
	p.mu.RLock()
	entries := make([]CooldownEntry, 0, len(p.entries))
	for key, entry := range p.entries {
		if entry.until.After(now) {
			entries = append(entries, CooldownEntry{
				Key:          key,
				Until:        entry.until,
				RemainingSec: ceilSeconds(entry.until.Sub(now)),
				Reason:       entry.reason,
			})
		}
	}
	p.mu.RUnlock()
	slices.SortFunc(entries, func(a, b CooldownEntry) int {
		if c := a.Until.Compare(b.Until); c != 0 {
			return c
		}
		return compareStrings(string(a.Key), string(b.Key))
	})
	return entries
}

func ceilSeconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int((d + time.Second - 1) / time.Second)
}
