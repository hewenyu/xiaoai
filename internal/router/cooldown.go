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
}

type CooldownPool struct {
	mu    sync.RWMutex
	until map[EndpointKey]time.Time
}

func NewCooldownPool() *CooldownPool {
	return &CooldownPool{until: make(map[EndpointKey]time.Time)}
}

func (p *CooldownPool) MarkCooldown(key EndpointKey, now time.Time, d time.Duration) {
	if d <= 0 {
		return
	}
	until := now.Add(d)
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, expires := range p.until {
		if !expires.After(now) {
			delete(p.until, k)
		}
	}
	if until.After(p.until[key]) {
		p.until[key] = until
	}
}

func (p *CooldownPool) IsCoolingDown(key EndpointKey, now time.Time) bool {
	_, cooling := p.remaining(key, now)
	return cooling
}

func (p *CooldownPool) remaining(key EndpointKey, now time.Time) (time.Duration, bool) {
	p.mu.RLock()
	until, ok := p.until[key]
	p.mu.RUnlock()
	if !ok || !until.After(now) {
		return 0, false
	}
	return until.Sub(now), true
}

func (p *CooldownPool) ClearCooldown(key EndpointKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.until[key]
	delete(p.until, key)
	return ok
}

func (p *CooldownPool) ListCooldowns(now time.Time) []CooldownEntry {
	p.mu.RLock()
	entries := make([]CooldownEntry, 0, len(p.until))
	for key, until := range p.until {
		if until.After(now) {
			entries = append(entries, CooldownEntry{Key: key, Until: until, RemainingSec: ceilSeconds(until.Sub(now))})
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
