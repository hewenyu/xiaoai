package router

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hewenyu/xiaoai/internal/openrouter"
)

const (
	defaultPollInterval = 60 * time.Second
	fetchConcurrency    = 4
)

var errClosed = errors.New("路由器已经关闭")

type Router struct {
	source         ConfigSource
	fetcher        EndpointFetcher
	clock          Clock
	onRefreshError func(error)

	snapshot  atomic.Pointer[Snapshot]
	cooldowns *CooldownPool
	sticky    *StickyCache
	audit     *AuditLogRing

	refreshMu sync.Mutex

	stateMu       sync.Mutex
	global        GlobalConfig
	groups        []GroupConfig
	endpoints     map[string]modelEndpoints
	boundaryTimer Timer
	pollTimer     Timer
	nextPollAt    time.Time
	timerGen      uint64
	pollCtx       context.Context
	cancelPoll    context.CancelFunc
	closed        bool
}

type Option func(*Router)

func WithClock(clock Clock) Option {
	return func(r *Router) { r.clock = clock }
}

func WithRefreshErrorHandler(handler func(error)) Option {
	return func(r *Router) { r.onRefreshError = handler }
}

func New(source ConfigSource, fetcher EndpointFetcher, opts ...Option) *Router {
	r := &Router{
		source:  source,
		fetcher: fetcher,
		clock:   systemClock{},

		onRefreshError: func(error) {},
		cooldowns:      NewCooldownPool(),
		sticky:         NewStickyCache(DefaultStickyCapacity),
		audit:          NewAuditLogRing(),
		endpoints:      make(map[string]modelEndpoints),
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

func (r *Router) Snapshot() *Snapshot { return r.snapshot.Load() }

func (r *Router) OpenRouterAPIKey() string {
	snap := r.snapshot.Load()
	if snap == nil {
		return ""
	}
	return snap.global.OpenRouterAPIKey
}

func (r *Router) Start(ctx context.Context) error {
	r.stateMu.Lock()
	if r.closed || r.cancelPoll != nil {
		r.stateMu.Unlock()
		return errors.New("路由器已经启动或已经关闭")
	}
	r.pollCtx, r.cancelPoll = context.WithCancel(ctx)
	pollCtx := r.pollCtx
	r.stateMu.Unlock()

	err := r.Refresh(pollCtx)
	r.armPoll()
	return err
}

func (r *Router) armPoll() {
	r.stateMu.Lock()
	defer r.stateMu.Unlock()
	if r.closed || r.pollCtx == nil || r.pollCtx.Err() != nil {
		return
	}
	interval := defaultPollInterval
	if snap := r.snapshot.Load(); snap != nil {
		interval = snap.global.pollInterval()
	}
	pollCtx := r.pollCtx
	r.nextPollAt = r.clock.Now().Add(interval)
	r.pollTimer = r.clock.AfterFunc(interval, func() {
		if pollCtx.Err() != nil {
			return
		}
		if err := r.Refresh(pollCtx); err != nil && pollCtx.Err() == nil {
			r.onRefreshError(err)
		}
		r.armPoll()
	})
}

func (r *Router) Close() {
	r.stateMu.Lock()
	r.closed = true
	r.timerGen++
	if r.boundaryTimer != nil {
		r.boundaryTimer.Stop()
		r.boundaryTimer = nil
	}
	if r.pollTimer != nil {
		r.pollTimer.Stop()
		r.pollTimer = nil
	}
	r.nextPollAt = time.Time{}
	if r.cancelPoll != nil {
		r.cancelPoll()
	}
	r.stateMu.Unlock()

	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
}

func (r *Router) scheduledPoll() time.Time {
	r.stateMu.Lock()
	defer r.stateMu.Unlock()
	if r.pollCtx == nil || r.pollCtx.Err() != nil {
		return time.Time{}
	}
	return r.nextPollAt
}

func (r *Router) Refresh(ctx context.Context) error { return r.reload(ctx, false) }

func (r *Router) Recompile(ctx context.Context) error { return r.reload(ctx, true) }

func (r *Router) reload(ctx context.Context, reuseFetched bool) error {
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()

	r.stateMu.Lock()
	closed, cached := r.closed, r.endpoints
	r.stateMu.Unlock()
	if closed {
		return errClosed
	}
	global, groups, err := r.source.RouterConfig(ctx)
	if err != nil {
		return fmt.Errorf("加载路由配置: %w", err)
	}
	models := candidateModels(groups)
	stale := models
	if reuseFetched {
		stale = slices.DeleteFunc(slices.Clone(models), func(modelID string) bool {
			return !cached[modelID].fetchedAt.IsZero()
		})
	}
	fetched := r.fetchAll(ctx, global.OpenRouterAPIKey, stale)

	r.stateMu.Lock()
	defer r.stateMu.Unlock()
	if r.closed {
		return errClosed
	}
	now := r.clock.Now()
	next := make(map[string]modelEndpoints, len(models))
	for _, modelID := range models {
		next[modelID] = cached[modelID]
	}
	var fetchErrs []error
	for i, modelID := range stale {
		if fetched[i].err != nil {
			entry := next[modelID]
			entry.err = fetched[i].err.Error()
			next[modelID] = entry
			fetchErrs = append(fetchErrs, fetched[i].err)
			continue
		}
		next[modelID] = modelEndpoints{endpoints: fetched[i].endpoints, fetchedAt: now}
	}
	r.global, r.groups, r.endpoints = global, groups, next
	r.publishLocked(now)
	return errors.Join(fetchErrs...)
}

func candidateModels(groups []GroupConfig) []string {
	var models []string
	for _, g := range groups {
		if !g.Enabled || g.Validate() != nil {
			continue
		}
		for _, m := range g.Models {
			models = append(models, m.ModelID)
		}
	}
	slices.Sort(models)
	return slices.Compact(models)
}

type fetchResult struct {
	endpoints []openrouter.Endpoint
	err       error
}

func (r *Router) fetchAll(ctx context.Context, apiKey string, models []string) []fetchResult {
	results := make([]fetchResult, len(models))
	slots := make(chan struct{}, fetchConcurrency)
	var wg sync.WaitGroup
	for i, modelID := range models {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			results[i].endpoints, results[i].err = r.fetcher.ListEndpoints(ctx, apiKey, modelID)
		}()
	}
	wg.Wait()
	return results
}

func (r *Router) publishLocked(now time.Time) {
	snap := compileSnapshot(now, r.global, r.groups, r.endpoints)
	r.snapshot.Store(snap)

	r.timerGen++
	gen := r.timerGen
	if r.boundaryTimer != nil {
		r.boundaryTimer.Stop()
		r.boundaryTimer = nil
	}
	if !snap.hasWake {
		return
	}
	r.boundaryTimer = r.clock.AfterFunc(snap.nextWake.Sub(now), func() { r.onBoundary(gen) })
}

func (r *Router) onBoundary(gen uint64) {
	r.stateMu.Lock()
	defer r.stateMu.Unlock()
	if r.closed || gen != r.timerGen {
		return
	}
	r.publishLocked(r.clock.Now())
}

func (r *Router) BindSession(groupAlias, sessionID string, key EndpointKey) {
	snap := r.snapshot.Load()
	if snap == nil {
		return
	}
	r.sticky.Bind(groupAlias, sessionID, key, r.clock.Now(), snap.global.stickyTTL())
}

func (r *Router) MarkCooldown(key EndpointKey, d time.Duration, reason string) {
	r.cooldowns.MarkCooldown(key, r.clock.Now(), d, reason)
}

func (r *Router) IsCoolingDown(key EndpointKey) bool {
	return r.cooldowns.IsCoolingDown(key, r.clock.Now())
}

func (r *Router) ClearCooldown(key EndpointKey) bool { return r.cooldowns.ClearCooldown(key) }

func (r *Router) ListCooldowns(now time.Time) []CooldownEntry { return r.cooldowns.ListCooldowns(now) }

func (r *Router) AppendLog(entry AuditEntry) { r.audit.Append(entry) }

func (r *Router) ListLogs() []AuditEntry { return r.audit.ListLogs() }
