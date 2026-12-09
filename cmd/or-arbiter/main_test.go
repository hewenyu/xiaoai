package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hewenyu/xiaoai/internal/config"
	"github.com/hewenyu/xiaoai/internal/openrouter"
	"github.com/hewenyu/xiaoai/internal/router"
	"github.com/hewenyu/xiaoai/internal/store"
)

const (
	testInternalKey = "internal-key"
	testAdminPass   = "admin-pass"
	testUpstreamKey = "sk-or-v1-integration-0123456789abcdef"

	endpointsJSON = `{"data":{"id":"acme/alpha","endpoints":[
  {"name":"P1 | acme/alpha","provider_name":"P1","tag":"p1/fp8","quantization":"fp8","context_length":128000,
   "supported_parameters":["tools","max_tokens"],"status":0,"uptime_last_30m":99.5,
   "latency_last_30m":{"p50":300,"p90":800},"throughput_last_30m":{"p50":80,"p90":60},
   "pricing":{"prompt":"0.00001","completion":"0.00001","request":"0","discount":0}},
  {"name":"Full | acme/alpha","provider_name":"Full","tag":"full","quantization":"fp16","context_length":128000,
   "supported_parameters":["tools","max_tokens"],"status":0,"uptime_last_30m":99.9,
   "latency_last_30m":{"p50":300,"p90":800},"throughput_last_30m":{"p50":80,"p90":60},
   "pricing":{"prompt":"0.0001","completion":"0.0001","request":"0","discount":0}}]}}`

	upstreamStream = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":4}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":3}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
)

type fakeOpenRouter struct {
	srv *httptest.Server

	mu              sync.Mutex
	headers         []http.Header
	bodies          [][]byte
	endpointFetches int
	endpointsDown   bool
}

func newFakeOpenRouter(t *testing.T) *fakeOpenRouter {
	f := &fakeOpenRouter{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/models/acme/alpha/endpoints", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		f.endpointFetches++
		down := f.endpointsDown
		f.mu.Unlock()
		if down {
			http.Error(w, "upstream unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, endpointsJSON)
	})
	mux.HandleFunc("POST /api/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.headers = append(f.headers, r.Header.Clone())
		f.bodies = append(f.bodies, body)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, upstreamStream)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOpenRouter) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.headers)
}

func (f *fakeOpenRouter) fetches() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.endpointFetches
}

func (f *fakeOpenRouter) setEndpointsDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.endpointsDown = down
}

func (f *fakeOpenRouter) first() (http.Header, []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.headers[0], f.bodies[0]
}

type client struct {
	t    *testing.T
	base string
}

func (c client) do(method, path, body string, headers ...string) (*http.Response, string) {
	c.t.Helper()
	req, err := http.NewRequest(method, c.base+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatalf("构造 %s %s: %v", method, path, err)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := noRedirect.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	payload, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatalf("读取 %s %s 的响应体: %v", method, path, err)
	}
	return res, string(payload)
}

func (c client) expect(status int, method, path, body string, headers ...string) (*http.Response, string) {
	c.t.Helper()
	res, payload := c.do(method, path, body, headers...)
	if res.StatusCode != status {
		c.t.Fatalf("%s %s 状态码 = %d，期望 %d；响应体：%s", method, path, res.StatusCode, status, payload)
	}
	return res, payload
}

type steppedTimer struct {
	clock  *steppedClock
	due    time.Time
	fn     func()
	active bool
}

func (t *steppedTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	wasActive := t.active
	t.active = false
	return wasActive
}

type steppedClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*steppedTimer
}

func newSteppedClock() *steppedClock {
	return &steppedClock{now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
}

func (c *steppedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *steppedClock) AfterFunc(d time.Duration, f func()) router.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &steppedTimer{clock: c, due: c.now.Add(d), fn: f, active: true}
	c.timers = append(c.timers, timer)
	return timer
}

func (c *steppedClock) advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	for {
		c.timers = slices.DeleteFunc(c.timers, func(timer *steppedTimer) bool { return !timer.active })
		var next *steppedTimer
		for _, timer := range c.timers {
			if !timer.due.After(target) && (next == nil || timer.due.Before(next.due)) {
				next = timer
			}
		}
		if next == nil {
			break
		}
		next.active = false
		c.now = next.due
		c.mu.Unlock()
		next.fn()
		c.mu.Lock()
	}
	c.now = target
	c.mu.Unlock()
}

func seedGroupAndKey(t *testing.T, dbPath string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库: %v", err)
	}
	defer st.Close()
	key, fee := testUpstreamKey, 1.0
	if _, err := st.UpdateSettings(ctx, store.SettingsPatch{OpenRouterAPIKey: &key, FeeMultiplier: &fee}); err != nil {
		t.Fatalf("写入设置: %v", err)
	}
	if _, err := st.CreateGroup(ctx, router.GroupConfig{
		Alias: "sonnet-cheap", Protocol: router.ProtocolBoth, Enabled: true,
		BaselinePrompt1M: 100, BaselineCompletion1M: 100, MaxDiscountRatio: 0.5,
		PriceMode: openrouter.PriceModeStrict, FailoverTTFTMs: 2500, CooldownSec: 90,
		Models: []router.ModelCandidate{{ModelID: "acme/alpha", Tier: 1}},
	}); err != nil {
		t.Fatalf("写入路由组: %v", err)
	}
}

func startApp(t *testing.T, upstream *fakeOpenRouter) (*app, client) {
	t.Helper()
	return startAppAt(t, upstream, filepath.Join(t.TempDir(), "arbiter.db"), router.SystemClock())
}

func startAppAt(t *testing.T, upstream *fakeOpenRouter, dbPath string, clock router.Clock) (*app, client) {
	t.Helper()
	cfg := config.Config{
		DBPath:         dbPath,
		InternalAPIKey: testInternalKey,
		AdminPassword:  testAdminPass,
	}
	a, err := newApp(context.Background(), cfg, upstream.srv.URL, clock)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	front := httptest.NewServer(a.handler)
	t.Cleanup(func() {
		front.Close()
		_ = a.close()
	})
	return a, client{t: t, base: front.URL}
}

func TestFullAssemblyFromEmptyDatabaseToProxiedStream(t *testing.T) {
	upstream := newFakeOpenRouter(t)
	a, c := startApp(t, upstream)
	admin := []string{"Authorization", "Bearer " + testAdminPass}
	const request = `{"model":"sonnet-cheap","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`

	res, body := c.expect(http.StatusOK, "GET", "/healthz", "")
	if body != `{"status":"ok"}` || res.Header.Get("Content-Type") != "application/json" {
		t.Errorf("GET /healthz = %q（%s）", body, res.Header.Get("Content-Type"))
	}
	c.expect(http.StatusMethodNotAllowed, "POST", "/healthz", "")
	c.expect(http.StatusNotFound, "GET", "/", "")
	res, _ = c.expect(http.StatusTemporaryRedirect, "GET", "/admin", "")
	if got := res.Header.Get("Location"); got != "/admin/" {
		t.Errorf("GET /admin Location = %q，期望 /admin/", got)
	}
	res, body = c.expect(http.StatusOK, "GET", "/admin/", "")
	isHTML := strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") &&
		res.Header.Get("Content-Security-Policy") != "" &&
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(body)), "<!doctype html>")
	isConsole := strings.Contains(body, "or-arbiter admin console") || strings.Contains(body, "cc.xiaoai.orarbiter.admin")
	if !isHTML || !isConsole {
		t.Errorf("GET /admin/ = %s（%s）", body, res.Header.Get("Content-Type"))
	}

	c.expect(http.StatusUnauthorized, "GET", "/admin/api/settings", "")
	c.expect(http.StatusUnauthorized, "GET", "/admin/api/settings", "", "Authorization", "Bearer "+testInternalKey)
	c.expect(http.StatusNoContent, "OPTIONS", "/admin/api/settings", "", "Origin", "http://localhost:5173")
	c.expect(http.StatusUnauthorized, "POST", "/v1/messages", request)
	c.expect(http.StatusUnauthorized, "POST", "/v1/messages", request, "x-api-key", testAdminPass)
	c.expect(http.StatusMethodNotAllowed, "GET", "/v1/messages", "", "x-api-key", testInternalKey)

	_, body = c.expect(http.StatusOK, "GET", "/v1/models", "", "x-api-key", testInternalKey)
	if body != `{"object":"list","data":[]}` {
		t.Errorf("空库时 GET /v1/models = %s", body)
	}
	_, body = c.expect(http.StatusOK, "GET", "/admin/api/settings", "", admin...)
	if !strings.Contains(body, `"has_openrouter_api_key":false`) {
		t.Errorf("空库时的设置 = %s", body)
	}

	c.expect(http.StatusCreated, "POST", "/admin/api/groups",
		`{"alias":"sonnet-cheap","baseline_prompt_1m":100,"baseline_completion_1m":100,"price_mode":"strict","models":[{"model_id":"acme/alpha","tier":1}]}`, admin...)
	res, body = c.expect(http.StatusServiceUnavailable, "POST", "/v1/messages", request, "x-api-key", testInternalKey)
	if res.Header.Get("X-Arbiter-Fail-Reason") != "empty_pool" || !strings.Contains(body, "overloaded_error") {
		t.Errorf("未配置上游密钥时 = %s，Fail-Reason %q", body, res.Header.Get("X-Arbiter-Fail-Reason"))
	}
	if got := upstream.calls(); got != 0 {
		t.Fatalf("未配置密钥时上游收到 %d 个转发请求，期望 0", got)
	}

	_, body = c.expect(http.StatusOK, "PUT", "/admin/api/settings", `{"openrouter_api_key":"`+testUpstreamKey+`","fee_multiplier":1}`, admin...)
	if strings.Contains(body, testUpstreamKey) || !strings.Contains(body, `"openrouter_api_key_masked":"sk-or-****cdef"`) {
		t.Errorf("保存密钥后的响应 = %s", body)
	}
	_, body = c.expect(http.StatusOK, "GET", "/v1/models", "", "Authorization", "Bearer "+testInternalKey)
	if !strings.Contains(body, `"id":"sonnet-cheap"`) {
		t.Errorf("GET /v1/models = %s，期望含 sonnet-cheap", body)
	}

	res, body = c.expect(http.StatusOK, "POST", "/v1/messages", request, "x-api-key", testInternalKey, "anthropic-version", "2023-06-01")
	if body != upstreamStream {
		t.Errorf("下游收到的流 = %q，期望 %q", body, upstreamStream)
	}
	for name, want := range map[string]string{
		"X-Arbiter-Group": "sonnet-cheap", "X-Arbiter-Model": "acme/alpha", "X-Arbiter-Provider": "p1/fp8",
		"X-Arbiter-Quantization": "fp8", "X-Arbiter-Discount": "0.10", "X-Arbiter-Hop": "0",
		"X-Arbiter-Price-In": "10.00", "X-Arbiter-Price-Out": "10.00",
	} {
		if got := res.Header.Get(name); got != want {
			t.Errorf("%s = %q，期望 %q", name, got, want)
		}
	}
	if got := upstream.calls(); got != 1 {
		t.Fatalf("上游收到 %d 个转发请求，期望 1", got)
	}
	forwarded, forwardedBody := upstream.first()
	if got := forwarded.Get("Authorization"); got != "Bearer "+testUpstreamKey {
		t.Errorf("上游 Authorization = %q", got)
	}
	if forwarded.Get("X-Api-Key") != "" || forwarded.Get("Anthropic-Version") != "2023-06-01" {
		t.Errorf("上游请求头 = %v", forwarded)
	}
	var sent struct {
		Model    string `json:"model"`
		Provider struct {
			Only           []string `json:"only"`
			AllowFallbacks *bool    `json:"allow_fallbacks"`
			MaxPrice       struct {
				Prompt, Completion float64
				Request            *float64
			} `json:"max_price"`
		} `json:"provider"`
	}
	if err := json.Unmarshal(forwardedBody, &sent); err != nil {
		t.Fatalf("上游请求体：%v", err)
	}
	if sent.Model != "acme/alpha" || len(sent.Provider.Only) != 1 || sent.Provider.Only[0] != "p1/fp8" ||
		sent.Provider.AllowFallbacks == nil || *sent.Provider.AllowFallbacks ||
		sent.Provider.MaxPrice.Prompt != 50 || sent.Provider.MaxPrice.Completion != 50 ||
		sent.Provider.MaxPrice.Request == nil || *sent.Provider.MaxPrice.Request != 0 {
		t.Errorf("上游请求体的路由锁 = %s", forwardedBody)
	}

	_, body = c.expect(http.StatusOK, "GET", "/admin/api/logs", "", admin...)
	if !strings.Contains(body, `"outcome":"success"`) || !strings.Contains(body, `"outcome":"empty_pool"`) || !strings.Contains(body, `"completion_tokens":3`) {
		t.Errorf("GET /admin/api/logs = %s", body)
	}
	_, body = c.expect(http.StatusOK, "GET", "/admin/api/pools/live", "", admin...)
	if !strings.Contains(body, `"provider_tag":"p1/fp8"`) || !strings.Contains(body, `"reason":"above_red_line"`) {
		t.Errorf("GET /admin/api/pools/live = %s", body)
	}

	if err := a.close(); err != nil {
		t.Errorf("关停：%v", err)
	}
	if err := a.router.Refresh(context.Background()); err == nil {
		t.Error("关停后路由器仍能刷新")
	}
	if _, err := a.store.GetSettings(context.Background()); err == nil {
		t.Error("关停后数据库仍能读取")
	}
}

func TestBackgroundPollRefetchesEndpointsOnInterval(t *testing.T) {
	upstream := newFakeOpenRouter(t)
	dbPath := filepath.Join(t.TempDir(), "arbiter.db")
	seedGroupAndKey(t, dbPath)
	clock := newSteppedClock()
	started := clock.Now()
	a, c := startAppAt(t, upstream, dbPath, clock)
	admin := []string{"Authorization", "Bearer " + testAdminPass}
	expectFetches := func(when string, want int) {
		t.Helper()
		if got := upstream.fetches(); got != want {
			t.Fatalf("%s：/endpoints 被拉取 %d 次，期望 %d 次", when, got, want)
		}
	}
	expectLiveTimes := func(when string, compiledAt, nextPollAt time.Time) {
		t.Helper()
		_, body := c.expect(http.StatusOK, "GET", "/admin/api/pools/live", "", admin...)
		var live struct {
			CompiledAt time.Time `json:"compiled_at"`
			NextPollAt time.Time `json:"next_poll_at"`
		}
		if err := json.Unmarshal([]byte(body), &live); err != nil {
			t.Fatalf("%s：GET /admin/api/pools/live：%v；%s", when, err, body)
		}
		if !live.CompiledAt.Equal(compiledAt) || !live.NextPollAt.Equal(nextPollAt) {
			t.Errorf("%s：compiled_at = %v，next_poll_at = %v，期望 %v 和 %v", when, live.CompiledAt, live.NextPollAt, compiledAt, nextPollAt)
		}
	}

	expectFetches("启动之后", 1)
	expectLiveTimes("启动之后", started, started.Add(time.Minute))

	clock.advance(59 * time.Second)
	expectFetches("第 59 秒", 1)
	clock.advance(time.Second)
	expectFetches("第 60 秒", 2)
	expectLiveTimes("第一次巡检之后", started.Add(time.Minute), started.Add(2*time.Minute))
	clock.advance(time.Minute)
	expectFetches("第 120 秒", 3)

	if err := a.close(); err != nil {
		t.Fatalf("关停：%v", err)
	}
	clock.advance(time.Hour)
	expectFetches("关停之后", 3)
}

func TestAppStartsWhenFirstEndpointFetchFails(t *testing.T) {
	upstream := newFakeOpenRouter(t)
	upstream.setEndpointsDown(true)
	dbPath := filepath.Join(t.TempDir(), "arbiter.db")
	seedGroupAndKey(t, dbPath)
	clock := newSteppedClock()
	_, c := startAppAt(t, upstream, dbPath, clock)
	admin := []string{"Authorization", "Bearer " + testAdminPass}
	const request = `{"model":"sonnet-cheap","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`

	if got := upstream.fetches(); got != 1 {
		t.Fatalf("启动时 /endpoints 被拉取 %d 次，期望 1 次", got)
	}
	c.expect(http.StatusOK, "GET", "/healthz", "")
	_, body := c.expect(http.StatusOK, "GET", "/admin/api/settings", "", admin...)
	if !strings.Contains(body, `"has_openrouter_api_key":true`) {
		t.Errorf("首次拉取失败后的设置 = %s", body)
	}
	_, body = c.expect(http.StatusOK, "GET", "/admin/api/pools/live", "", admin...)
	if !strings.Contains(body, `"fetch_errors":[{"model_id":"acme/alpha"`) || !strings.Contains(body, `"entries":[]`) {
		t.Errorf("首次拉取失败后的 /pools/live = %s，期望带 acme/alpha 的拉取错误且没有候选", body)
	}
	res, _ := c.expect(http.StatusServiceUnavailable, "POST", "/v1/messages", request, "x-api-key", testInternalKey)
	if got := res.Header.Get("X-Arbiter-Fail-Reason"); got != "empty_pool" {
		t.Errorf("首次拉取失败后转发请求的 Fail-Reason = %q，期望 empty_pool", got)
	}
	if got := upstream.calls(); got != 0 {
		t.Errorf("没有候选时上游收到 %d 个转发请求，期望 0", got)
	}

	upstream.setEndpointsDown(false)
	clock.advance(time.Minute)

	_, body = c.expect(http.StatusOK, "GET", "/v1/models", "", "x-api-key", testInternalKey)
	if !strings.Contains(body, `"id":"sonnet-cheap"`) {
		t.Errorf("上游恢复并巡检一次之后 GET /v1/models = %s，期望含 sonnet-cheap", body)
	}
}

func TestNewAppFailsOnUnusableDatabasePath(t *testing.T) {
	upstream := newFakeOpenRouter(t)
	cfg := config.Config{DBPath: filepath.Join(t.TempDir(), "missing-dir", "arbiter.db"), InternalAPIKey: "k", AdminPassword: "p"}
	if a, err := newApp(context.Background(), cfg, upstream.srv.URL, router.SystemClock()); err == nil {
		_ = a.close()
		t.Fatal("数据库路径不可用时 newApp 应当返回错误")
	}
}

func TestRunRequiresSecrets(t *testing.T) {
	t.Setenv(config.EnvInternalAPIKey, "")
	t.Setenv(config.EnvAdminPassword, "p")
	err := run()
	if err == nil || !strings.Contains(err.Error(), config.EnvInternalAPIKey) {
		t.Errorf("缺少 INTERNAL_API_KEY 时 run() = %v，期望带变量名的错误", err)
	}
}

func TestServerNeverCutsLongStreams(t *testing.T) {
	srv := newServer(http.NotFoundHandler())
	if srv.WriteTimeout != 0 || srv.ReadTimeout != 0 {
		t.Errorf("WriteTimeout = %v，ReadTimeout = %v，期望都是 0", srv.WriteTimeout, srv.ReadTimeout)
	}
	if srv.ReadHeaderTimeout != 10*time.Second {
		t.Errorf("ReadHeaderTimeout = %v，期望 10s", srv.ReadHeaderTimeout)
	}
}

func TestServeShutsDownWhenContextIsCancelled(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)

	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln, mux) }()

	res, err := http.Get("http://" + ln.Addr().String() + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz 状态码 = %d，期望 200", res.StatusCode)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve 返回 %v，期望 nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ctx 取消 5 秒后 serve 仍未返回")
	}

	if _, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second); err == nil {
		t.Error("serve 返回后监听端口仍可连接")
	}
}
