package admin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hewenyu/xiaoai/internal/openrouter"
	"github.com/hewenyu/xiaoai/internal/router"
	"github.com/hewenyu/xiaoai/internal/store"
)

const (
	adminPassword = "admin-password-for-tests"
	fullAPIKey    = "sk-or-v1-0123456789abcdefghijklmnopqrstuvwxyz"
	maskedAPIKey  = "sk-or-****wxyz"
	alphaModel    = "acme/alpha"
	minimalGroup  = `{"alias":"sonnet-cheap","baseline_prompt_1m":100,"baseline_completion_1m":100,"models":[{"model_id":"acme/alpha","tier":1}]}`
)

type manualClock struct{ at time.Time }

func (c *manualClock) Now() time.Time { return c.at }

func (*manualClock) AfterFunc(time.Duration, func()) router.Timer { return idleTimer{} }

func (c *manualClock) advance(d time.Duration) { c.at = c.at.Add(d) }

type idleTimer struct{}

func (idleTimer) Stop() bool { return true }

type countingFetcher struct {
	mu        sync.Mutex
	endpoints map[string][]openrouter.Endpoint
	errs      map[string]error
	calls     map[string]int
	keys      []string
}

func (f *countingFetcher) ListEndpoints(_ context.Context, apiKey, model string) ([]openrouter.Endpoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[model]++
	f.keys = append(f.keys, apiKey)
	if err := f.errs[model]; err != nil {
		return nil, err
	}
	out := slices.Clone(f.endpoints[model])
	for i := range out {
		out[i].ModelID = model
		out[i].Quantization = openrouter.NormalizeQuantization(out[i].Quantization)
	}
	return out, nil
}

func (f *countingFetcher) callsFor(model string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[model]
}

func (f *countingFetcher) lastKey() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.keys) == 0 {
		return ""
	}
	return f.keys[len(f.keys)-1]
}

func perToken(usdPer1M float64) openrouter.Price {
	return openrouter.Price(strconv.FormatFloat(usdPer1M/1e6, 'g', -1, 64))
}

func endpoint(tag string, usdPer1M float64) openrouter.Endpoint {
	uptime := 99.0
	return openrouter.Endpoint{
		Name:              tag,
		ProviderName:      tag,
		Tag:               tag,
		Quantization:      "fp8",
		ContextLength:     128000,
		UptimeLast30m:     &uptime,
		LatencyLast30m:    &openrouter.PercentileStats{P90: 800},
		ThroughputLast30m: &openrouter.PercentileStats{P90: 50},
		Pricing:           openrouter.Pricing{Prompt: perToken(usdPer1M), Completion: perToken(usdPer1M)},
	}
}

type harness struct {
	t       *testing.T
	store   *store.Store
	router  *router.Router
	fetcher *countingFetcher
	clock   *manualClock
	handler http.Handler
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "arbiter.db"))
	if err != nil {
		t.Fatalf("打开数据库: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := &harness{
		t:     t,
		store: st,
		clock: &manualClock{at: time.Date(2026, 12, 9, 20, 0, 0, 0, time.FixedZone("UTC+8", 8*60*60))},
		fetcher: &countingFetcher{
			endpoints: map[string][]openrouter.Endpoint{alphaModel: {endpoint("p1", 10), endpoint("p2", 20), endpoint("pricey", 90)}},
			calls:     make(map[string]int),
		},
	}
	h.router = router.New(st, h.fetcher, router.WithClock(h.clock))
	t.Cleanup(h.router.Close)
	if err := h.router.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	mux := http.NewServeMux()
	New(st, h.router, adminPassword, WithNow(h.clock.Now)).Register(mux)
	h.handler = mux
	return h
}

func (h *harness) do(method, target, body string, headers ...string) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminPassword)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func (h *harness) mustDo(status int, method, target, body string) map[string]any {
	h.t.Helper()
	rec := h.do(method, target, body)
	if rec.Code != status {
		h.t.Fatalf("%s %s 状态码 = %d，期望 %d；响应体：%s", method, target, rec.Code, status, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		h.t.Errorf("%s %s Content-Type = %q", method, target, got)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		h.t.Fatalf("%s %s 响应体不是 JSON 对象：%v；%s", method, target, err, rec.Body.String())
	}
	return decoded
}

func (h *harness) expectError(rec *httptest.ResponseRecorder, status int, code string) {
	h.t.Helper()
	if rec.Code != status {
		h.t.Fatalf("状态码 = %d，期望 %d；响应体：%s", rec.Code, status, rec.Body.String())
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code != code || body.Error.Message == "" {
		h.t.Errorf("错误体 = %s，期望 code=%s 且 message 非空", rec.Body.String(), code)
	}
}

func (h *harness) startPolling() {
	h.t.Helper()
	if err := h.router.Start(context.Background()); err != nil {
		h.t.Fatalf("Start: %v", err)
	}
}

func expectSameJSON(t *testing.T, what string, got []byte, want string) {
	t.Helper()
	var gotValue, wantValue any
	if err := json.Unmarshal(got, &gotValue); err != nil {
		t.Fatalf("%s 不是 JSON：%v；%s", what, err, got)
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatalf("%s 的期望值不是 JSON：%v", what, err)
	}
	if !reflect.DeepEqual(gotValue, wantValue) {
		t.Errorf("%s =\n%s\n期望\n%s", what, got, want)
	}
}

func (h *harness) activeAliases() []string {
	var aliases []string
	for _, m := range h.router.ActiveModels(h.clock.Now()) {
		aliases = append(aliases, m.Alias)
	}
	return aliases
}

func (h *harness) createGroup() int64 {
	h.t.Helper()
	created := h.mustDo(http.StatusCreated, http.MethodPost, "/admin/api/groups", minimalGroup)
	return int64(created["id"].(float64))
}

func TestEveryRouteRequiresTheAdminPassword(t *testing.T) {
	h := newHarness(t)
	routes := []struct{ method, target string }{
		{"GET", "/admin/api/settings"}, {"PUT", "/admin/api/settings"},
		{"GET", "/admin/api/groups"}, {"POST", "/admin/api/groups"}, {"PUT", "/admin/api/groups/1"}, {"DELETE", "/admin/api/groups/1"},
		{"POST", "/admin/api/groups/1/block-provider"}, {"POST", "/admin/api/refresh"}, {"GET", "/admin/api/pools/live"},
		{"DELETE", "/admin/api/cooldowns?key=a"}, {"DELETE", "/admin/api/cooldowns/YQ"}, {"GET", "/admin/api/logs"},
		{"GET", "/admin/api/no-such-route"},
	}
	credentials := map[string]string{
		"没有 Authorization": "",
		"密码错误":             "Bearer wrong-password",
		"不是 Bearer":        "Basic " + adminPassword,
		"空 Bearer":         "Bearer ",
	}
	for _, route := range routes {
		for name, credential := range credentials {
			rec := h.do(route.method, route.target, `{}`, "Authorization", credential)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s（%s）状态码 = %d，期望 401", route.method, route.target, name, rec.Code)
				continue
			}
			h.expectError(rec, http.StatusUnauthorized, codeUnauthorized)
		}
	}
	if got := h.fetcher.callsFor(alphaModel); got != 0 {
		t.Errorf("未鉴权的请求触发了 %d 次拉取", got)
	}
}

func TestCORSPreflightIsAnsweredBeforeAuthentication(t *testing.T) {
	h := newHarness(t)
	cases := []struct {
		origin  string
		allowed bool
	}{
		{"http://localhost:5173", true},
		{"http://localhost", true},
		{"http://127.0.0.1:8090", true},
		{"http://127.0.0.1", true},
		{"https://localhost:5173", false},
		{"http://localhost.evil.example", false},
		{"http://evil.example", false},
		{"http://127.0.0.1.evil.example:80", false},
		{"http://user@localhost:5173", false},
		{"null", false},
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.origin, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodOptions, "/admin/api/settings", nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			req.Header.Set("Access-Control-Request-Method", "PUT")
			rec := httptest.NewRecorder()
			h.handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusNoContent {
				t.Fatalf("OPTIONS 状态码 = %d，期望 204", rec.Code)
			}
			want := map[string]string{"Access-Control-Allow-Origin": "", "Access-Control-Allow-Headers": "", "Access-Control-Allow-Methods": ""}
			if tc.allowed {
				want = map[string]string{
					"Access-Control-Allow-Origin":  tc.origin,
					"Access-Control-Allow-Headers": "Authorization, Content-Type",
					"Access-Control-Allow-Methods": "GET, POST, PUT, DELETE, OPTIONS",
				}
			}
			for name, value := range want {
				if got := rec.Header().Get(name); got != value {
					t.Errorf("%s = %q，期望 %q", name, got, value)
				}
			}
		})
	}

	rec := h.do(http.MethodGet, "/admin/api/settings", "", "Origin", "http://localhost:5173")
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Errorf("带 Origin 的 GET：状态码 %d，Allow-Origin %q", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}
	rec = h.do(http.MethodGet, "/admin/api/settings", "", "Origin", "http://localhost:5173", "Authorization", "Bearer nope")
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Errorf("鉴权失败的跨域 GET：状态码 %d，Allow-Origin %q", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestSettingsMaskTheAPIKeyAndRefreshAfterSave(t *testing.T) {
	h := newHarness(t)
	h.createGroup()
	if got := h.fetcher.callsFor(alphaModel); got != 1 {
		t.Fatalf("建组后拉取了 %d 次，期望 1 次", got)
	}

	initial := h.do(http.MethodGet, "/admin/api/settings", "")
	if got, want := initial.Body.String(),
		`{"fee_multiplier":1.055,"poll_interval_sec":60,"allow_null_telemetry":false,"sticky_ttl_sec":300,"has_openrouter_api_key":false,"openrouter_api_key_masked":""}`; got != want {
		t.Errorf("默认设置 = %s，期望 %s", got, want)
	}

	noKey := h.mustDo(http.StatusOK, http.MethodPut, "/admin/api/settings", `{"sticky_ttl_sec":120}`)
	if noKey["sticky_ttl_sec"] != 120.0 || noKey["has_openrouter_api_key"] != false {
		t.Errorf("没有密钥时保存 = %v", noKey)
	}
	if got := h.fetcher.callsFor(alphaModel); got != 1 {
		t.Errorf("没有密钥时保存设置后拉取了 %d 次，期望仍是 1 次（只重编译）", got)
	}

	saved := h.do(http.MethodPut, "/admin/api/settings", `{"openrouter_api_key":"  `+fullAPIKey+`  ","fee_multiplier":1.1}`)
	if saved.Code != http.StatusOK {
		t.Fatalf("保存密钥状态码 = %d：%s", saved.Code, saved.Body.String())
	}
	if got, want := saved.Body.String(),
		`{"fee_multiplier":1.1,"poll_interval_sec":60,"allow_null_telemetry":false,"sticky_ttl_sec":120,"has_openrouter_api_key":true,"openrouter_api_key_masked":"`+maskedAPIKey+`"}`; got != want {
		t.Errorf("保存后的设置 = %s，期望 %s", got, want)
	}
	if got := h.router.OpenRouterAPIKey(); got != fullAPIKey {
		t.Errorf("保存后路由快照里的密钥 = %q，期望去掉首尾空白的完整密钥", got)
	}
	if got := h.fetcher.callsFor(alphaModel); got != 2 {
		t.Errorf("保存密钥后拉取了 %d 次，期望 2 次（立即 Refresh）", got)
	}
	if got := h.fetcher.lastKey(); got != fullAPIKey {
		t.Errorf("Refresh 用的密钥 = %q", got)
	}

	for name, body := range map[string]string{
		"未传":   `{"poll_interval_sec":30}`,
		"空串":   `{"openrouter_api_key":"","allow_null_telemetry":true}`,
		"空白":   `{"openrouter_api_key":"   "}`,
		"null": `{"openrouter_api_key":null}`,
	} {
		rec := h.do(http.MethodPut, "/admin/api/settings", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s：状态码 = %d：%s", name, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), fullAPIKey) {
			t.Errorf("%s：响应体回显了完整密钥：%s", name, rec.Body.String())
		}
		if got := h.router.OpenRouterAPIKey(); got != fullAPIKey {
			t.Errorf("%s：密钥被改成了 %q", name, got)
		}
	}

	for _, body := range []string{
		`{"openrouter_api_key":"` + maskedAPIKey + `"}`,
		`{"openrouter_api_key":"****"}`,
		`{"fee_multiplier":0}`,
		`{"poll_interval_sec":1}`,
		`{"sticky_ttl_sec":-1}`,
	} {
		h.expectError(h.do(http.MethodPut, "/admin/api/settings", body), http.StatusBadRequest, codeInvalidConfig)
	}
	h.expectError(h.do(http.MethodPut, "/admin/api/settings", `{"fee_multiplier":`), http.StatusBadRequest, codeInvalidBody)

	final := h.mustDo(http.StatusOK, http.MethodGet, "/admin/api/settings", "")
	if final["openrouter_api_key_masked"] != maskedAPIKey || final["poll_interval_sec"] != 30.0 || final["allow_null_telemetry"] != true || final["fee_multiplier"] != 1.1 {
		t.Errorf("被拒绝的更新之后设置 = %v", final)
	}
	stored, err := h.store.GetSettings(context.Background())
	if err != nil || stored.OpenRouterAPIKey != fullAPIKey {
		t.Errorf("数据库里的密钥 = %q（%v），掩码不应覆盖它", stored.OpenRouterAPIKey, err)
	}
}

func TestShortAPIKeyIsFullyMasked(t *testing.T) {
	h := newHarness(t)
	saved := h.mustDo(http.StatusOK, http.MethodPut, "/admin/api/settings", `{"openrouter_api_key":"sk-or-short-key"}`)
	if saved["openrouter_api_key_masked"] != "****" || saved["has_openrouter_api_key"] != true {
		t.Errorf("短密钥的脱敏结果 = %v", saved)
	}
}

func TestGroupLifecycleRecompilesTheRoutingTable(t *testing.T) {
	h := newHarness(t)

	empty := h.do(http.MethodGet, "/admin/api/groups", "")
	if got := empty.Body.String(); got != `{"groups":[]}` {
		t.Errorf("没有路由组时 = %s，期望 {\"groups\":[]}", got)
	}

	created := h.do(http.MethodPost, "/admin/api/groups", minimalGroup)
	if created.Code != http.StatusCreated {
		t.Fatalf("创建状态码 = %d：%s", created.Code, created.Body.String())
	}
	var group groupView
	if err := json.Unmarshal(created.Body.Bytes(), &group); err != nil {
		t.Fatalf("创建响应：%v", err)
	}
	if group.ID <= 0 || group.Alias != "sonnet-cheap" || group.Protocol != router.ProtocolBoth || !group.Enabled ||
		group.MaxDiscountRatio != 0.5 || group.PriceMode != openrouter.PriceModeBlended || group.FailoverTTFTMs != 2500 ||
		group.CooldownSec != 90 || group.UpdatedAt == 0 {
		t.Errorf("创建的路由组没有套用默认值：%+v", group)
	}
	if !strings.Contains(created.Body.String(), `"blocked_providers":[]`) {
		t.Errorf("blocked_providers 应当序列化成 []：%s", created.Body.String())
	}
	if got := h.activeAliases(); !slices.Equal(got, []string{"sonnet-cheap"}) {
		t.Errorf("创建后路由表里的可用模型 = %v，期望立即重编译出 sonnet-cheap", got)
	}

	h.expectError(h.do(http.MethodPost, "/admin/api/groups", minimalGroup), http.StatusConflict, codeAliasConflict)
	h.expectError(h.do(http.MethodPost, "/admin/api/groups", `{"alias":"no-models","baseline_prompt_1m":1,"baseline_completion_1m":1}`),
		http.StatusBadRequest, codeInvalidConfig)
	h.expectError(h.do(http.MethodPost, "/admin/api/groups", `{"alias":`), http.StatusBadRequest, codeInvalidBody)

	id := strconv.FormatInt(group.ID, 10)
	disabled := strings.Replace(minimalGroup, `{"alias"`, `{"enabled":false,"protocol":"messages","alias"`, 1)
	updated := h.mustDo(http.StatusOK, http.MethodPut, "/admin/api/groups/"+id, disabled)
	if updated["enabled"] != false || updated["protocol"] != "messages" || updated["id"] != float64(group.ID) {
		t.Errorf("PUT /groups/{id} = %v", updated)
	}
	if got := h.activeAliases(); len(got) != 0 {
		t.Errorf("停用后可用模型 = %v，期望为空", got)
	}

	viaBody := strings.Replace(minimalGroup, `{"alias"`, `{"id":`+id+`,"max_discount_ratio":0.25,"alias"`, 1)
	updated = h.mustDo(http.StatusOK, http.MethodPut, "/admin/api/groups", viaBody)
	if updated["max_discount_ratio"] != 0.25 || updated["enabled"] != true {
		t.Errorf("PUT /groups（id 在请求体里）= %v", updated)
	}
	if got := h.activeAliases(); !slices.Equal(got, []string{"sonnet-cheap"}) {
		t.Errorf("重新启用后可用模型 = %v", got)
	}

	h.expectError(h.do(http.MethodPut, "/admin/api/groups/"+id, strings.Replace(minimalGroup, `{"alias"`, `{"id":999,"alias"`, 1)),
		http.StatusBadRequest, codeInvalidBody)
	h.expectError(h.do(http.MethodPut, "/admin/api/groups", minimalGroup), http.StatusBadRequest, codeInvalidBody)
	h.expectError(h.do(http.MethodPut, "/admin/api/groups/abc", minimalGroup), http.StatusBadRequest, codeInvalidBody)
	h.expectError(h.do(http.MethodPut, "/admin/api/groups/999", minimalGroup), http.StatusNotFound, codeNotFound)
	h.expectError(h.do(http.MethodPut, "/admin/api/groups/"+id, `{"alias":"sonnet-cheap","baseline_prompt_1m":-1,"baseline_completion_1m":1,"models":[{"model_id":"acme/alpha","tier":1}]}`),
		http.StatusBadRequest, codeInvalidConfig)

	listed := h.mustDo(http.StatusOK, http.MethodGet, "/admin/api/groups", "")
	if groups := listed["groups"].([]any); len(groups) != 1 || groups[0].(map[string]any)["max_discount_ratio"] != 0.25 {
		t.Errorf("列表 = %v", listed)
	}

	h.expectError(h.do(http.MethodDelete, "/admin/api/groups", ""), http.StatusBadRequest, codeInvalidBody)
	h.expectError(h.do(http.MethodDelete, "/admin/api/groups/999", ""), http.StatusNotFound, codeNotFound)
	deleted := h.mustDo(http.StatusOK, http.MethodDelete, "/admin/api/groups/"+id, "")
	if deleted["deleted"] != true {
		t.Errorf("DELETE /groups/{id} = %v", deleted)
	}
	if got := h.activeAliases(); len(got) != 0 {
		t.Errorf("删除后可用模型 = %v，期望为空", got)
	}

	second := h.createGroup()
	deleted = h.mustDo(http.StatusOK, http.MethodDelete, "/admin/api/groups?id="+strconv.FormatInt(second, 10), "")
	if deleted["deleted"] != true || len(h.activeAliases()) != 0 {
		t.Errorf("DELETE /groups?id= = %v，可用模型 %v", deleted, h.activeAliases())
	}
}

func TestBlockProviderRecompiles(t *testing.T) {
	h := newHarness(t)
	id := strconv.FormatInt(h.createGroup(), 10)

	blocked := h.mustDo(http.StatusOK, http.MethodPost, "/admin/api/groups/"+id+"/block-provider", `{"provider":"  P1 "}`)
	if got := blocked["blocked_providers"].([]any); len(got) != 1 || got[0] != "p1" {
		t.Errorf("blocked_providers = %v，期望 [p1]", got)
	}
	pool := h.router.LivePools(h.clock.Now()).Pools[0]
	var reasons []string
	for _, rejected := range pool.Rejected {
		reasons = append(reasons, rejected.ProviderTag+":"+rejected.Reason)
	}
	if !slices.Contains(reasons, "p1:blocked_provider") {
		t.Errorf("拉黑后被剔除的端点 = %v，期望含 p1:blocked_provider", reasons)
	}
	for _, entry := range pool.Entries {
		if entry.Candidate.ProviderTag == "p1" {
			t.Error("拉黑后 p1 仍在候选里")
		}
	}

	h.expectError(h.do(http.MethodPost, "/admin/api/groups/"+id+"/block-provider", `{"provider":" "}`), http.StatusBadRequest, codeInvalidConfig)
	h.expectError(h.do(http.MethodPost, "/admin/api/groups/"+id+"/block-provider", `nope`), http.StatusBadRequest, codeInvalidBody)
	h.expectError(h.do(http.MethodPost, "/admin/api/groups/999/block-provider", `{"provider":"p2"}`), http.StatusNotFound, codeNotFound)
}

func TestRefreshRefetchesAndReportsTheSnapshot(t *testing.T) {
	h := newHarness(t)
	h.createGroup()
	before := h.fetcher.callsFor(alphaModel)

	stats := h.do(http.MethodPost, "/admin/api/refresh", "")

	want := `{"compiled_at":"2026-12-09T12:00:00Z","next_wake_at":null,"next_poll_at":null,"poll_interval_sec":60,"groups":1,"candidates":2,"rejected":1,"fetch_errors":0}`
	if stats.Code != http.StatusOK || stats.Body.String() != want {
		t.Errorf("POST /refresh = %d %s，期望 200 %s", stats.Code, stats.Body.String(), want)
	}
	if got := h.fetcher.callsFor(alphaModel); got != before+1 {
		t.Errorf("强制刷新后拉取次数 = %d，期望 %d", got, before+1)
	}
}

func TestLivePoolsCooldownsAndLogs(t *testing.T) {
	h := newHarness(t)

	emptyPools := h.do(http.MethodGet, "/admin/api/pools/live", "")
	if got, want := emptyPools.Body.String(),
		`{"compiled_at":"2026-12-09T12:00:00Z","next_wake_at":null,"next_poll_at":null,"poll_interval_sec":60,"now":"2026-12-09T12:00:00Z","pools":[],"cooldowns":[]}`; got != want {
		t.Errorf("没有路由组时 /pools/live = %s，期望 %s", got, want)
	}
	if got := h.do(http.MethodGet, "/admin/api/logs", "").Body.String(); got != `{"logs":[]}` {
		t.Errorf("没有日志时 /logs = %s", got)
	}

	h.createGroup()
	p1 := router.NewEndpointKey(alphaModel, "p1", "fp8")
	p2 := router.NewEndpointKey(alphaModel, "p2", "fp8")
	h.router.MarkCooldown(p1, 90*time.Second, "ttft_timeout")
	h.router.MarkCooldown(p2, 30*time.Second, "upstream_status_429")

	live := h.do(http.MethodGet, "/admin/api/pools/live", "")
	for _, field := range []string{"pools", "entries", "rejected", "fetch_errors", "cooldowns"} {
		if strings.Contains(live.Body.String(), `"`+field+`":null`) {
			t.Errorf("%s 被序列化成了 null：%s", field, live.Body.String())
		}
	}
	var view struct {
		Pools []struct {
			GroupID     int64  `json:"group_id"`
			Alias       string `json:"alias"`
			Enabled     bool   `json:"enabled"`
			Entries     []poolEntryView
			Rejected    []rejectedView
			FetchErrors []fetchErrorView `json:"fetch_errors"`
		}
		Cooldowns []cooldownView
	}
	if err := json.Unmarshal(live.Body.Bytes(), &view); err != nil {
		t.Fatalf("/pools/live：%v", err)
	}
	if len(view.Pools) != 1 || view.Pools[0].Alias != "sonnet-cheap" || !view.Pools[0].Enabled || len(view.Pools[0].Entries) != 2 {
		t.Fatalf("/pools/live 的路由池 = %+v", view.Pools)
	}
	if !strings.Contains(live.Body.String(), `"fetch_errors":[]`) {
		t.Errorf("fetch_errors 应当序列化成 []：%s", live.Body.String())
	}
	for _, entry := range view.Pools[0].Entries {
		if !entry.CoolingDown || entry.Rank != 0 || entry.CooldownRemainingSec == 0 || entry.CooldownReason == "" {
			t.Errorf("冷却中的条目 = %+v", entry)
		}
	}
	if got := view.Pools[0].Rejected; len(got) != 1 || got[0].ProviderTag != "pricey" || got[0].Reason != router.ReasonAboveRedLine {
		t.Errorf("被剔除的端点 = %+v", got)
	}
	wantCooldowns := []cooldownView{
		{ID: base64.RawURLEncoding.EncodeToString([]byte(p2)), Key: p2, Until: h.clock.at.Add(30 * time.Second).UTC(), RemainingSec: 30, Reason: "upstream_status_429"},
		{ID: base64.RawURLEncoding.EncodeToString([]byte(p1)), Key: p1, Until: h.clock.at.Add(90 * time.Second).UTC(), RemainingSec: 90, Reason: "ttft_timeout"},
	}
	if !slices.Equal(view.Cooldowns, wantCooldowns) {
		t.Errorf("冷却列表 = %+v，期望 %+v", view.Cooldowns, wantCooldowns)
	}

	h.expectError(h.do(http.MethodDelete, "/admin/api/cooldowns", ""), http.StatusBadRequest, codeInvalidBody)
	h.expectError(h.do(http.MethodDelete, "/admin/api/cooldowns/@@@", ""), http.StatusBadRequest, codeInvalidBody)
	if string(p1) != "acme/alpha|p1|fp8" {
		t.Fatalf("冷却键 = %q，这个用例要求键里有 /", p1)
	}
	cleared := h.mustDo(http.StatusOK, http.MethodDelete, "/admin/api/cooldowns?key="+url.QueryEscape(string(p1)), "")
	if cleared["cleared"] != true || h.router.IsCoolingDown(p1) || !h.router.IsCoolingDown(p2) {
		t.Errorf("?key= 解除冷却 = %v；p1 冷却中=%v，p2 冷却中=%v", cleared, h.router.IsCoolingDown(p1), h.router.IsCoolingDown(p2))
	}
	again := h.mustDo(http.StatusOK, http.MethodDelete, "/admin/api/cooldowns?key="+url.QueryEscape(string(p1)), "")
	if again["cleared"] != false {
		t.Errorf("重复解除应当返回 cleared=false：%v", again)
	}
	cleared = h.mustDo(http.StatusOK, http.MethodDelete, "/admin/api/cooldowns/"+wantCooldowns[0].ID, "")
	if cleared["cleared"] != true || h.router.IsCoolingDown(p2) {
		t.Errorf("按 id 解除冷却 = %v；p2 冷却中=%v", cleared, h.router.IsCoolingDown(p2))
	}

	h.router.AppendLog(router.AuditEntry{Time: h.clock.at, RequestID: "req-1", GroupAlias: "sonnet-cheap", Protocol: "messages", Outcome: "empty_pool", StatusCode: 503})
	h.router.AppendLog(router.AuditEntry{
		Time: h.clock.at.Add(time.Second), RequestID: "req-2", GroupAlias: "sonnet-cheap", Protocol: "responses", SessionID: "s",
		ModelID: alphaModel, ProviderTag: "p2", Quantization: "fp8", Outcome: "success", StatusCode: 200, Attempts: 2, Hop: 1,
		DiscountRatio: 0.2, Stream: true, TTFTMs: 840, DurationMs: 5300, PromptTokens: 12, CompletionTokens: 345,
	})
	logs := h.do(http.MethodGet, "/admin/api/logs", "")
	wantLogs := `{"logs":[` +
		`{"time":"2026-12-09T12:00:01Z","request_id":"req-2","group_alias":"sonnet-cheap","protocol":"responses","session_id":"s","model_id":"acme/alpha","provider_tag":"p2","quantization":"fp8","outcome":"success","error":"","status_code":200,"attempts":2,"hop":1,"discount_ratio":0.2,"stream":true,"ttft_ms":840,"duration_ms":5300,"prompt_tokens":12,"completion_tokens":345},` +
		`{"time":"2026-12-09T12:00:00Z","request_id":"req-1","group_alias":"sonnet-cheap","protocol":"messages","session_id":"","model_id":"","provider_tag":"","quantization":"","outcome":"empty_pool","error":"","status_code":503,"attempts":0,"hop":0,"discount_ratio":0,"stream":false,"ttft_ms":0,"duration_ms":0,"prompt_tokens":0,"completion_tokens":0}]}`
	if got := logs.Body.String(); got != wantLogs {
		t.Errorf("/logs =\n%s\n期望\n%s", got, wantLogs)
	}
}

func TestOversizedAdminBodyIsRejected(t *testing.T) {
	h := newHarness(t)
	rec := h.do(http.MethodPost, "/admin/api/groups", `{"alias":"`+strings.Repeat("a", maxBodyBytes)+`"}`)
	h.expectError(rec, http.StatusBadRequest, codeInvalidBody)
}

const (
	fullGroup = `{"alias":"full","protocol":"messages","enabled":true,"baseline_prompt_1m":100,"baseline_completion_1m":200,
"max_discount_ratio":0.4,"price_mode":"strict","failover_ttft_ms":4000,"cooldown_sec":120,
"models":[{"model_id":"acme/alpha","tier":2},{"model_id":"acme/missing","tier":1}],
"filters":{"min_context_length":1000,"allowed_quantizations":["fp16","fp8"],"tools_quantizations":["fp16"],
"min_uptime":90,"max_ttft_p90_ms":5000,"min_throughput_p90_tps":10},
"schedule":{"valid_from":1796083200,"valid_until":1798761600,"grace_buffer_sec":30,"utc_days":["mon","tue","wed","thu","fri"],
"utc_start":800,"utc_end":2000,"windows":[{"utc_days":["wed"],"utc_start":900,"utc_end":1800}]},
"blocked_providers":["blocked"]}`
	replacedGroup = `{"alias":"full-v2","protocol":"responses","enabled":false,"baseline_prompt_1m":50,"baseline_completion_1m":75,
"max_discount_ratio":0.6,"price_mode":"blended","failover_ttft_ms":1500,"cooldown_sec":30,
"models":[{"model_id":"acme/alpha","tier":3}],
"filters":{"min_context_length":2000,"allowed_quantizations":["fp8"],"tools_quantizations":["fp8","fp16"],
"min_uptime":95,"max_ttft_p90_ms":3000,"min_throughput_p90_tps":20},
"schedule":{"valid_from":1796169600,"valid_until":1798848000,"grace_buffer_sec":45,"utc_days":["sat","sun"],
"utc_start":100,"utc_end":2300,"windows":[{"utc_days":["sun"],"utc_start":200,"utc_end":400},{"utc_start":600,"utc_end":700}]},
"blocked_providers":["other","blocked"]}`
)

func TestGroupFieldsSurviveCreateReplaceAndReadBack(t *testing.T) {
	h := newHarness(t)
	storedGroup := func(what string) []byte {
		t.Helper()
		listed := h.mustDo(http.StatusOK, http.MethodGet, "/admin/api/groups", "")
		groups := listed["groups"].([]any)
		if len(groups) != 1 {
			t.Fatalf("%s：列表里有 %d 个路由组，期望 1 个", what, len(groups))
		}
		group := groups[0].(map[string]any)
		if updatedAt, ok := group["updated_at"].(float64); !ok || updatedAt <= 0 {
			t.Errorf("%s：updated_at = %v，期望正的 Unix 秒", what, group["updated_at"])
		}
		delete(group, "updated_at")
		encoded, err := json.Marshal(group)
		if err != nil {
			t.Fatalf("%s：%v", what, err)
		}
		return encoded
	}
	withID := func(body string, id int64) string {
		return strings.Replace(body, `{"alias"`, `{"id":`+strconv.FormatInt(id, 10)+`,"alias"`, 1)
	}

	created := h.mustDo(http.StatusCreated, http.MethodPost, "/admin/api/groups", fullGroup)
	id := int64(created["id"].(float64))
	expectSameJSON(t, "POST 之后 GET 回读的路由组", storedGroup("POST"), withID(fullGroup, id))

	h.mustDo(http.StatusOK, http.MethodPut, "/admin/api/groups/"+strconv.FormatInt(id, 10), replacedGroup)
	expectSameJSON(t, "PUT 之后 GET 回读的路由组", storedGroup("PUT"), withID(replacedGroup, id))

	h.mustDo(http.StatusOK, http.MethodPut, "/admin/api/groups/"+strconv.FormatInt(id, 10), minimalGroup)
	expectSameJSON(t, "PUT 最小请求体之后 GET 回读的路由组", storedGroup("PUT 最小请求体"),
		`{"id":`+strconv.FormatInt(id, 10)+`,"alias":"sonnet-cheap","protocol":"both","enabled":true,"baseline_prompt_1m":100,
"baseline_completion_1m":100,"max_discount_ratio":0.5,"price_mode":"blended","failover_ttft_ms":2500,"cooldown_sec":90,
"models":[{"model_id":"acme/alpha","tier":1}],"filters":{},"schedule":{},"blocked_providers":[]}`)
}

func TestLivePoolsExposeEveryField(t *testing.T) {
	h := newHarness(t)
	h.mustDo(http.StatusOK, http.MethodPut, "/admin/api/settings", `{"fee_multiplier":1.25}`)
	h.startPolling()
	night := endpoint("night", 8)
	night.Quantization, night.ProviderName, night.Pricing.Completion = "fp16", "Night Cloud", perToken(16)
	maxCompletion, maxPrompt := 4096, 100000
	night.MaxCompletionTokens, night.MaxPromptTokens = &maxCompletion, &maxPrompt
	windowPrompt, windowCompletion, windowStart, windowEnd := perToken(4), perToken(8), 1130, 1330
	night.Pricing.Overrides = []openrouter.PricingOverride{
		{Prompt: &windowPrompt, Completion: &windowCompletion, UTCStart: &windowStart, UTCEnd: &windowEnd},
	}
	mid := endpoint("mid", 12)
	mid.Pricing.Completion = perToken(24)
	h.fetcher.endpoints[alphaModel] = []openrouter.Endpoint{night, mid, endpoint("over", 90), endpoint("blocked", 5)}
	h.fetcher.errs = map[string]error{"acme/missing": errors.New("上游 503")}

	created := h.mustDo(http.StatusCreated, http.MethodPost, "/admin/api/groups", fullGroup)
	id := strconv.FormatInt(int64(created["id"].(float64)), 10)
	idle := h.mustDo(http.StatusCreated, http.MethodPost, "/admin/api/groups",
		strings.Replace(minimalGroup, `{"alias":"sonnet-cheap"`, `{"enabled":false,"alias":"idle"`, 1))
	idleID := strconv.FormatInt(int64(idle["id"].(float64)), 10)
	h.clock.advance(40 * time.Second)
	h.mustDo(http.StatusOK, http.MethodPost, "/admin/api/groups/"+id+"/block-provider", `{"provider":"blocked"}`)
	h.router.MarkCooldown(router.NewEndpointKey(alphaModel, "mid", "fp8"), 45*time.Second, "ttft_timeout")
	h.clock.advance(5 * time.Second)

	live := h.do(http.MethodGet, "/admin/api/pools/live", "")

	if live.Code != http.StatusOK {
		t.Fatalf("GET /pools/live 状态码 = %d：%s", live.Code, live.Body.String())
	}
	expectSameJSON(t, "GET /pools/live", live.Body.Bytes(), `{
"compiled_at":"2026-12-09T12:00:40Z","next_wake_at":"2026-12-09T13:29:30Z","next_poll_at":"2026-12-09T12:01:00Z",
"poll_interval_sec":60,"now":"2026-12-09T12:00:45Z",
"pools":[
 {"group_id":`+id+`,"alias":"full","protocol":"messages","price_mode":"strict","enabled":true,"schedule_active":true,"config_error":"",
  "entries":[
   {"rank":1,"key":"acme/alpha|night|fp16","model_id":"acme/alpha","tier":2,"provider_tag":"night","provider_name":"Night Cloud",
    "quantization":"fp16","max_price":{"prompt":32,"completion":64,"request":0},"bare_prompt_1m":4,"bare_completion_1m":8,
    "real_prompt_1m":5,"real_completion_1m":10,"weighted_real_cost_1m":30,"weighted_discount_ratio":0.05,
    "has_complete_telemetry":true,"uptime":99,"latency_p90_ms":800,"throughput_p90":50,"context_length":128000,
    "max_completion_tokens":4096,"max_prompt_tokens":100000,"closing_in_sec":5325,
    "cooling_down":false,"cooldown_remaining_sec":0,"cooldown_reason":""},
   {"rank":0,"key":"acme/alpha|mid|fp8","model_id":"acme/alpha","tier":2,"provider_tag":"mid","provider_name":"mid",
    "quantization":"fp8","max_price":{"prompt":32,"completion":64,"request":0},"bare_prompt_1m":12,"bare_completion_1m":24,
    "real_prompt_1m":15,"real_completion_1m":30,"weighted_real_cost_1m":90,"weighted_discount_ratio":0.15,
    "has_complete_telemetry":true,"uptime":99,"latency_p90_ms":800,"throughput_p90":50,"context_length":128000,
    "max_completion_tokens":null,"max_prompt_tokens":null,"closing_in_sec":null,
    "cooling_down":true,"cooldown_remaining_sec":40,"cooldown_reason":"ttft_timeout"}],
  "rejected":[
   {"model_id":"acme/alpha","tier":2,"provider_tag":"over","provider_name":"over","quantization":"fp8","reason":"above_red_line",
    "detail":"裸价 prompt=90 completion=90 USD/1M，含费加权折数 0.9375，红线 0.4（strict）"},
   {"model_id":"acme/alpha","tier":2,"provider_tag":"blocked","provider_name":"blocked","quantization":"fp8","reason":"blocked_provider",
    "detail":"命中黑名单 blocked"}],
  "fetch_errors":[{"model_id":"acme/missing","error":"上游 503"}]},
 {"group_id":`+idleID+`,"alias":"idle","protocol":"both","price_mode":"blended","enabled":false,"schedule_active":true,"config_error":"",
  "entries":[],"rejected":[],"fetch_errors":[]}],
"cooldowns":[{"id":"YWNtZS9hbHBoYXxtaWR8ZnA4","key":"acme/alpha|mid|fp8","until":"2026-12-09T12:01:25Z","remaining_sec":40,"reason":"ttft_timeout"}]}`)

	refreshed := h.do(http.MethodPost, "/admin/api/refresh", "")

	expectSameJSON(t, "POST /refresh", refreshed.Body.Bytes(), `{"compiled_at":"2026-12-09T12:00:45Z","next_wake_at":"2026-12-09T13:29:30Z",
"next_poll_at":"2026-12-09T12:01:00Z","poll_interval_sec":60,"groups":2,"candidates":2,"rejected":2,"fetch_errors":1,"refresh_error":"上游 503"}`)
}
