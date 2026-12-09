package router

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hewenyu/xiaoai/internal/openrouter"
)

const timerStormLimit = 1000

type fakeTimer struct {
	clock    *fakeClock
	deadline time.Time
	fn       func()
	active   bool
}

func (t *fakeTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	wasActive := t.active
	t.active = false
	return wasActive
}

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
	delays []time.Duration
	fired  int
}

func newFakeClock(start string) *fakeClock {
	return &fakeClock{now: mustTime(start)}
}

func mustTime(s string) time.Time {
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return at
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &fakeTimer{clock: c, deadline: c.now.Add(d), fn: f, active: true}
	c.timers = append(c.timers, timer)
	c.delays = append(c.delays, d)
	return timer
}

func (c *fakeClock) Set(at string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = mustTime(at)
}

func (c *fakeClock) AdvanceTo(t *testing.T, at string) {
	t.Helper()
	c.Advance(t, mustTime(at).Sub(c.Now()))
}

func (c *fakeClock) Advance(t *testing.T, d time.Duration) {
	t.Helper()
	c.mu.Lock()
	target := c.now.Add(d)
	for fired := 0; ; fired++ {
		if fired > timerStormLimit {
			c.mu.Unlock()
			t.Fatalf("一次推进里定时器触发超过 %d 次：延迟为零或负数的定时器在反复触发", timerStormLimit)
		}
		var due *fakeTimer
		for _, timer := range c.timers {
			if timer.active && !timer.deadline.After(target) && (due == nil || timer.deadline.Before(due.deadline)) {
				due = timer
			}
		}
		if due == nil {
			break
		}
		due.active = false
		if due.deadline.After(c.now) {
			c.now = due.deadline
		}
		c.fired++
		c.mu.Unlock()
		due.fn()
		c.mu.Lock()
	}
	c.timers = slices.DeleteFunc(c.timers, func(timer *fakeTimer) bool { return !timer.active })
	c.now = target
	c.mu.Unlock()
}

func (c *fakeClock) ActiveTimers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, timer := range c.timers {
		if timer.active {
			n++
		}
	}
	return n
}

func (c *fakeClock) Fired() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fired
}

func (c *fakeClock) Delays() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.delays)
}

type stubSource struct {
	mu     sync.Mutex
	global GlobalConfig
	groups []GroupConfig
	err    error
	calls  int
}

func (s *stubSource) RouterConfig(context.Context) (GlobalConfig, []GroupConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return GlobalConfig{}, nil, s.err
	}
	return s.global, slices.Clone(s.groups), nil
}

func (s *stubSource) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *stubSource) update(fn func(*stubSource)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
}

type stubFetcher struct {
	mu        sync.Mutex
	endpoints map[string][]openrouter.Endpoint
	errs      map[string]error
	calls     map[string]int
	keys      []string
}

func newStubFetcher() *stubFetcher {
	return &stubFetcher{
		endpoints: make(map[string][]openrouter.Endpoint),
		errs:      make(map[string]error),
		calls:     make(map[string]int),
	}
}

func (f *stubFetcher) ListEndpoints(_ context.Context, apiKey, modelID string) ([]openrouter.Endpoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[modelID]++
	f.keys = append(f.keys, apiKey)
	if err := f.errs[modelID]; err != nil {
		return nil, err
	}
	endpoints, ok := f.endpoints[modelID]
	if !ok {
		return nil, errors.New("stub: 未知模型 " + modelID)
	}
	out := slices.Clone(endpoints)
	for i := range out {
		out[i].ModelID = modelID
		out[i].Quantization = openrouter.NormalizeQuantization(out[i].Quantization)
	}
	return out, nil
}

func (f *stubFetcher) set(modelID string, endpoints ...openrouter.Endpoint) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.endpoints[modelID] = endpoints
}

func (f *stubFetcher) fail(modelID string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs[modelID] = err
}

func (f *stubFetcher) totalCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	total := 0
	for _, n := range f.calls {
		total += n
	}
	return total
}

func perToken(usdPer1M float64) openrouter.Price {
	return openrouter.Price(strconv.FormatFloat(usdPer1M/1e6, 'g', -1, 64))
}

func ptr[T any](v T) *T { return &v }

type epOption func(*openrouter.Endpoint)

func endpoint(tag, quant string, promptPer1M, completionPer1M float64, opts ...epOption) openrouter.Endpoint {
	ep := openrouter.Endpoint{
		Name:                tag,
		ProviderName:        tag,
		Tag:                 tag,
		Quantization:        quant,
		ContextLength:       128000,
		SupportedParameters: []string{"tools", "structured_outputs", "max_tokens"},
		UptimeLast30m:       ptr(99.0),
		LatencyLast30m:      &openrouter.PercentileStats{P90: 800},
		ThroughputLast30m:   &openrouter.PercentileStats{P90: 50},
		Pricing: openrouter.Pricing{
			Prompt:     perToken(promptPer1M),
			Completion: perToken(completionPer1M),
		},
	}
	for _, opt := range opts {
		opt(&ep)
	}
	return ep
}

func flat(tag, quant string, weightedCost float64, opts ...epOption) openrouter.Endpoint {
	return endpoint(tag, quant, weightedCost/5, weightedCost/5, opts...)
}

func withThroughput(p90 float64) epOption {
	return func(ep *openrouter.Endpoint) { ep.ThroughputLast30m = &openrouter.PercentileStats{P90: p90} }
}

func withoutTelemetry() epOption {
	return func(ep *openrouter.Endpoint) {
		ep.UptimeLast30m, ep.LatencyLast30m, ep.ThroughputLast30m = nil, nil, nil
	}
}

func withParams(params ...string) epOption {
	return func(ep *openrouter.Endpoint) { ep.SupportedParameters = params }
}

func withProviderName(name string) epOption {
	return func(ep *openrouter.Endpoint) { ep.ProviderName = name }
}

func withOverrides(overrides ...openrouter.PricingOverride) epOption {
	return func(ep *openrouter.Endpoint) { ep.Pricing.Overrides = overrides }
}

func baseGlobal() GlobalConfig {
	return GlobalConfig{
		OpenRouterAPIKey: "sk-or-test",
		FeeMultiplier:    1,
		PollIntervalSec:  60,
		StickyTTLSec:     300,
	}
}

func baseGroup(alias string, models ...ModelCandidate) GroupConfig {
	return GroupConfig{
		ID:                   1,
		Alias:                alias,
		Protocol:             ProtocolBoth,
		Enabled:              true,
		BaselinePrompt1M:     100,
		BaselineCompletion1M: 100,
		MaxDiscountRatio:     0.5,
		PriceMode:            openrouter.PriceModeBlended,
		FailoverTTFTMs:       2500,
		CooldownSec:          90,
		Models:               models,
	}
}

const (
	modelA = "acme/alpha"
	modelB = "acme/beta"
	start  = "2026-12-09T12:00:00Z"
)

type harness struct {
	t       *testing.T
	clock   *fakeClock
	source  *stubSource
	fetcher *stubFetcher
	router  *Router
}

func newHarness(t *testing.T, at string, global GlobalConfig, groups ...GroupConfig) *harness {
	t.Helper()
	h := &harness{
		t:       t,
		clock:   newFakeClock(at),
		source:  &stubSource{global: global, groups: groups},
		fetcher: newStubFetcher(),
	}
	h.router = New(h.source, h.fetcher, WithClock(h.clock))
	t.Cleanup(h.router.Close)
	return h
}

func (h *harness) refresh() {
	h.t.Helper()
	if err := h.router.Refresh(context.Background()); err != nil {
		h.t.Fatalf("Refresh: %v", err)
	}
}

func (h *harness) selectTags(req RouteRequest) []string {
	h.t.Helper()
	if req.Protocol == "" {
		req.Protocol = ProtocolMessages
	}
	selection, err := h.router.SelectCandidates(req)
	if err != nil {
		h.t.Fatalf("SelectCandidates(%+v): %v", req, err)
	}
	return tagsOf(selection.Candidates)
}

func (h *harness) selectErr(req RouteRequest) error {
	h.t.Helper()
	if req.Protocol == "" {
		req.Protocol = ProtocolMessages
	}
	selection, err := h.router.SelectCandidates(req)
	if err == nil {
		h.t.Fatalf("SelectCandidates(%+v) 没有返回错误，得到 %v", req, tagsOf(selection.Candidates))
	}
	return err
}

func tagsOf(candidates []Candidate) []string {
	tags := make([]string, 0, len(candidates))
	for _, c := range candidates {
		tags = append(tags, c.ProviderTag)
	}
	return tags
}

func assertTags(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("升舱顺序 = %v，期望 %v", got, want)
	}
}

func keyOf(modelID, tag, quant string) EndpointKey {
	return NewEndpointKey(modelID, tag, openrouter.NormalizeQuantization(quant))
}
