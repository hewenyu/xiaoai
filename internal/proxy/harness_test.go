package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hewenyu/xiaoai/internal/openrouter"
	"github.com/hewenyu/xiaoai/internal/router"
)

const (
	internalKey   = "internal-key-for-tests"
	openRouterKey = "sk-or-test-upstream"
	groupAlias    = "sonnet-cheap"
	modelID       = "acme/alpha"
	testTTFT      = 2500 * time.Millisecond
	guardTimeout  = 20 * time.Second
)

type fakeTimer struct {
	clock  *fakeClock
	d      time.Duration
	due    time.Time
	f      func()
	active bool
}

func (t *fakeTimer) Stop() bool {
	c := t.clock
	c.mu.Lock()
	override := c.stopOverride
	c.mu.Unlock()
	if override != nil {
		if handled, result := override(t); handled {
			return result
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	wasActive := t.active
	t.active = false
	return wasActive
}

func (t *fakeTimer) fire() {
	c := t.clock
	c.mu.Lock()
	wasActive := t.active
	t.active = false
	c.mu.Unlock()
	if wasActive {
		t.f()
	}
}

type fakeClock struct {
	mu           sync.Mutex
	cond         *sync.Cond
	now          time.Time
	timers       []*fakeTimer
	stopOverride func(*fakeTimer) (handled, result bool)
}

func newFakeClock() *fakeClock {
	c := &fakeClock{now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
	c.cond = sync.NewCond(&c.mu)
	return c
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, f func()) router.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &fakeTimer{clock: c, d: d, due: c.now.Add(d), f: f, active: true}
	c.timers = append(c.timers, timer)
	c.cond.Broadcast()
	return timer
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *fakeClock) elapse(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []*fakeTimer
	for _, timer := range c.timers {
		if timer.active && !timer.due.After(c.now) {
			due = append(due, timer)
		}
	}
	c.mu.Unlock()
	for _, timer := range due {
		timer.fire()
	}
}

func (c *fakeClock) await(t *testing.T, d time.Duration, n int) *fakeTimer {
	t.Helper()
	deadline := time.Now().Add(guardTimeout)
	wake := time.AfterFunc(guardTimeout, func() {
		c.mu.Lock()
		c.cond.Broadcast()
		c.mu.Unlock()
	})
	defer wake.Stop()
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		seen := 0
		for _, timer := range c.timers {
			if timer.d == d {
				seen++
				if seen == n {
					return timer
				}
			}
		}
		if time.Now().After(deadline) {
			t.Errorf("等不到第 %d 个时长为 %v 的定时器", n, d)
			return &fakeTimer{clock: c, f: func() {}}
		}
		c.cond.Wait()
	}
}

func (c *fakeClock) count(d time.Duration) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, timer := range c.timers {
		if timer.d == d {
			n++
		}
	}
	return n
}

type staticSource struct {
	global router.GlobalConfig
	groups []router.GroupConfig
}

func (s staticSource) RouterConfig(context.Context) (router.GlobalConfig, []router.GroupConfig, error) {
	return s.global, slices.Clone(s.groups), nil
}

type staticFetcher map[string][]openrouter.Endpoint

func (f staticFetcher) ListEndpoints(_ context.Context, _, model string) ([]openrouter.Endpoint, error) {
	out := slices.Clone(f[model])
	for i := range out {
		out[i].ModelID = model
		out[i].Quantization = openrouter.NormalizeQuantization(out[i].Quantization)
	}
	return out, nil
}

func ptr[T any](v T) *T { return &v }

func perToken(usdPer1M float64) openrouter.Price {
	return openrouter.Price(strconv.FormatFloat(usdPer1M/1e6, 'g', -1, 64))
}

func endpoint(tag, quant string, promptPer1M, completionPer1M float64, tweaks ...func(*openrouter.Endpoint)) openrouter.Endpoint {
	ep := openrouter.Endpoint{
		Name:                tag,
		ProviderName:        tag,
		Tag:                 tag,
		Quantization:        quant,
		ContextLength:       128000,
		SupportedParameters: []string{"tools", "structured_outputs", "max_tokens"},
		UptimeLast30m:       ptr(99.0),
		LatencyLast30m:      &openrouter.PercentileStats{P90: 800},
		ThroughputLast30m:   &openrouter.PercentileStats{P90: 5000},
		Pricing:             openrouter.Pricing{Prompt: perToken(promptPer1M), Completion: perToken(completionPer1M)},
	}
	for _, tweak := range tweaks {
		tweak(&ep)
	}
	return ep
}

type capturedRequest struct {
	tag    string
	path   string
	header http.Header
	body   []byte
}

type upstream struct {
	t       *testing.T
	srv     *httptest.Server
	release chan struct{}

	mu       sync.Mutex
	requests []capturedRequest
	scripts  map[string][]http.HandlerFunc
}

func newUpstream(t *testing.T) *upstream {
	u := &upstream{t: t, release: make(chan struct{}), scripts: make(map[string][]http.HandlerFunc)}
	u.srv = httptest.NewServer(http.HandlerFunc(u.serve))
	t.Cleanup(func() {
		close(u.release)
		u.srv.CloseClientConnections()
		u.srv.Close()
	})
	return u
}

func (u *upstream) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		u.t.Errorf("上游替身读取请求体: %v", err)
	}
	var parsed struct {
		Provider struct {
			Only []string `json:"only"`
		} `json:"provider"`
	}
	_ = json.Unmarshal(body, &parsed)
	tag := strings.Join(parsed.Provider.Only, ",")

	u.mu.Lock()
	u.requests = append(u.requests, capturedRequest{tag: tag, path: r.URL.Path, header: r.Header.Clone(), body: body})
	queue := u.scripts[tag]
	var script http.HandlerFunc
	switch len(queue) {
	case 0:
	case 1:
		script = queue[0]
	default:
		script, u.scripts[tag] = queue[0], queue[1:]
	}
	u.mu.Unlock()

	if script == nil {
		u.t.Errorf("上游替身收到没有脚本的端点 %q 的请求", tag)
		http.Error(w, "no script", http.StatusInternalServerError)
		return
	}
	script(w, r)
}

func (u *upstream) on(tag string, scripts ...http.HandlerFunc) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.scripts[tag] = scripts
}

func (u *upstream) captured() []capturedRequest {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.requests)
}

func (u *upstream) tags() []string {
	var tags []string
	for _, req := range u.captured() {
		tags = append(tags, req.tag)
	}
	return tags
}

func (u *upstream) hold(r *http.Request) {
	select {
	case <-r.Context().Done():
	case <-u.release:
	}
}

func sse(frames ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range frames {
			_, _ = io.WriteString(w, frame)
			w.(http.Flusher).Flush()
		}
	}
}

func (u *upstream) sseThenHang(sent chan<- struct{}, frames ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sse(frames...)(w, r)
		if sent != nil {
			close(sent)
		}
		u.hold(r)
	}
}

func respond(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

type bodyTap struct {
	base http.RoundTripper

	mu      sync.Mutex
	started int
	waiters []tapWaiter
}

type tapWaiter struct {
	attempt int
	after   int
	drained chan struct{}
}

func (t *bodyTap) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	attempt := t.started
	t.started++
	t.mu.Unlock()
	resp, err := t.base.RoundTrip(req)
	if err == nil {
		resp.Body = &tappedBody{ReadCloser: resp.Body, tap: t, attempt: attempt}
	}
	return resp, err
}

func (t *bodyTap) consumed(attempt, after int) <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	drained := make(chan struct{})
	t.waiters = append(t.waiters, tapWaiter{attempt: attempt, after: after, drained: drained})
	return drained
}

func (t *bodyTap) readStarting(attempt, delivered int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.waiters = slices.DeleteFunc(t.waiters, func(w tapWaiter) bool {
		if w.attempt != attempt || delivered < w.after {
			return false
		}
		close(w.drained)
		return true
	})
}

type tappedBody struct {
	io.ReadCloser
	tap       *bodyTap
	attempt   int
	delivered int
}

func (b *tappedBody) Read(p []byte) (int, error) {
	b.tap.readStarting(b.attempt, b.delivered)
	n, err := b.ReadCloser.Read(p)
	b.delivered += n
	return n, err
}

type harness struct {
	t        *testing.T
	clock    *fakeClock
	router   *router.Router
	upstream *upstream
	tap      *bodyTap
	handler  http.Handler
}

func (h *harness) fireTTFTOnceConsumed(attempt int, frames ...string) {
	consumed := h.tap.consumed(attempt, len(strings.Join(frames, "")))
	go func() {
		select {
		case <-consumed:
			h.clock.await(h.t, testTTFT, attempt+1).fire()
		case <-h.upstream.release:
		}
	}()
}

type setup struct {
	global    router.GlobalConfig
	group     router.GroupConfig
	endpoints []openrouter.Endpoint
}

func defaultSetup() setup {
	return setup{
		global: router.GlobalConfig{OpenRouterAPIKey: openRouterKey, FeeMultiplier: 1, PollIntervalSec: 60, StickyTTLSec: 300},
		group: router.GroupConfig{
			ID:                   1,
			Alias:                groupAlias,
			Protocol:             router.ProtocolBoth,
			Enabled:              true,
			BaselinePrompt1M:     100,
			BaselineCompletion1M: 100,
			MaxDiscountRatio:     0.5,
			PriceMode:            openrouter.PriceModeStrict,
			FailoverTTFTMs:       int(testTTFT / time.Millisecond),
			CooldownSec:          90,
			Models:               []router.ModelCandidate{{ModelID: modelID, Tier: 1}},
		},
		endpoints: []openrouter.Endpoint{
			endpoint("p1", "fp8", 10, 10),
			endpoint("p2", "fp16", 20, 20),
			endpoint("p3", "", 30, 30),
		},
	}
}

func newHarness(t *testing.T, tweaks ...func(*setup)) *harness {
	t.Helper()
	s := defaultSetup()
	for _, tweak := range tweaks {
		tweak(&s)
	}
	h := &harness{t: t, clock: newFakeClock(), upstream: newUpstream(t)}
	h.router = router.New(
		staticSource{global: s.global, groups: []router.GroupConfig{s.group}},
		staticFetcher{modelID: s.endpoints},
		router.WithClock(h.clock),
	)
	t.Cleanup(h.router.Close)
	if err := h.router.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	mux := http.NewServeMux()
	p := New(h.router, internalKey, WithBaseURL(h.upstream.srv.URL), WithClock(h.clock))
	h.tap = &bodyTap{base: p.client.Transport}
	p.client.Transport = h.tap
	p.Register(mux)
	h.handler = mux
	return h
}

func key(tag, quant string) router.EndpointKey {
	return router.NewEndpointKey(modelID, tag, openrouter.NormalizeQuantization(quant))
}

func (h *harness) request(path, body string, headers ...string) *http.Request {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), guardTimeout)
	h.t.Cleanup(cancel)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+internalKey)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Add(headers[i], headers[i+1])
	}
	return req
}

func (h *harness) serve(req *http.Request) *httptest.ResponseRecorder {
	h.t.Helper()
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func (h *harness) post(path, body string, headers ...string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.serve(h.request(path, body, headers...))
}

func (h *harness) cooldowns() map[router.EndpointKey]string {
	reasons := make(map[router.EndpointKey]string)
	for _, entry := range h.router.ListCooldowns(h.clock.Now()) {
		reasons[entry.Key] = entry.Reason
	}
	return reasons
}

func (h *harness) expectCooldownRemaining(k router.EndpointKey, wantSec int) {
	h.t.Helper()
	for _, entry := range h.router.ListCooldowns(h.clock.Now()) {
		if entry.Key == k {
			if entry.RemainingSec != wantSec {
				h.t.Errorf("%s 的冷却剩余 = %d 秒，期望 %d 秒", k, entry.RemainingSec, wantSec)
			}
			return
		}
	}
	h.t.Errorf("冷却池里没有 %s", k)
}

func dataPayloadBytes(frames ...string) int {
	total := 0
	for _, frame := range frames {
		for line := range strings.SplitSeq(frame, "\n") {
			if payload, ok := strings.CutPrefix(line, "data: "); ok {
				total += len(payload)
			}
		}
	}
	return total
}

func (h *harness) lastLog() router.AuditEntry {
	h.t.Helper()
	logs := h.router.ListLogs()
	if len(logs) == 0 {
		h.t.Fatal("审计日志为空")
	}
	return logs[0]
}

func (h *harness) expectCooldowns(want map[router.EndpointKey]string) {
	h.t.Helper()
	got := h.cooldowns()
	if len(got) != len(want) {
		h.t.Errorf("冷却池 = %v，期望 %v", got, want)
		return
	}
	for k, reason := range want {
		if got[k] != reason {
			h.t.Errorf("冷却池里 %s 的原因 = %q，期望 %q（全部：%v）", k, got[k], reason, got)
		}
	}
}

func expectHeader(t *testing.T, rec *httptest.ResponseRecorder, name, want string) {
	t.Helper()
	if got := rec.Header().Get(name); got != want {
		t.Errorf("响应头 %s = %q，期望 %q", name, got, want)
	}
}

func expectStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("状态码 = %d，期望 %d；响应体：%s", rec.Code, want, rec.Body.String())
	}
}

func expectJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Fatalf("响应体不是 JSON：%v；%s", err, got)
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatalf("期望值不是 JSON：%v", err)
	}
	gotCanonical, _ := json.Marshal(gotValue)
	wantCanonical, _ := json.Marshal(wantValue)
	if !bytes.Equal(gotCanonical, wantCanonical) {
		t.Errorf("JSON = %s，期望 %s", gotCanonical, wantCanonical)
	}
}

const (
	messagesBody  = `{"model":"sonnet-cheap","max_tokens":256,"stream":true,"messages":[{"role":"user","content":"hi"}]}`
	responsesBody = `{"model":"sonnet-cheap","stream":true,"input":"hi"}`
)

func messageStream(tag string) []string {
	return []string{
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_" + tag + "\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":12,\"output_tokens\":1}}}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello from " + tag + "\"}}\n\n",
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":7}}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	}
}

func responseStream(tag string) []string {
	return []string{
		"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_" + tag + "\",\"status\":\"in_progress\",\"error\":null}}\n\n",
		"data: {\"type\":\"response.in_progress\",\"response\":{\"id\":\"resp_" + tag + "\",\"status\":\"in_progress\",\"error\":null}}\n\n",
		"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"message\",\"status\":\"in_progress\"}}\n\n",
		"data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"hello from " + tag + "\"}\n\n",
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_" + tag + "\",\"status\":\"completed\",\"error\":null,\"usage\":{\"input_tokens\":9,\"output_tokens\":5}}}\n\n",
		"data: [DONE]\n\n",
	}
}
