package openrouter

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const endpointsFixture = `{
  "data": {
    "id": "deepseek/deepseek-v3.2",
    "name": "DeepSeek V3.2",
    "endpoints": [
      {
        "name": "DeepInfra | deepseek/deepseek-v3.2",
        "model_id": "deepseek/deepseek-v3.2",
        "provider_name": "DeepInfra",
        "tag": "deepinfra/fp4/flex",
        "quantization": "FP4",
        "context_length": 163840,
        "max_completion_tokens": 16384,
        "max_prompt_tokens": null,
        "supported_parameters": ["tools", "response_format", "max_tokens"],
        "status": 0,
        "uptime_last_30m": 99.5,
        "latency_last_30m": {"p50": 0.4, "p75": 0.6, "p90": 0.8, "p99": 2.1},
        "throughput_last_30m": {"p50": 60, "p75": 48, "p90": 41.5, "p99": 20},
        "perf_last_30m_by_workload": {
          "text_generation": {"latency": {"p50": 400, "p75": 600, "p90": 812, "p99": 2100}}
        },
        "pricing": {
          "prompt": "0.00000027",
          "completion": "0.0000004",
          "request": "0",
          "internal_reasoning": "0.0000011",
          "discount": 0.25,
          "overrides": [
            {"prompt": "0.000000135", "completion": "0.0000002", "utc_start": 1630, "utc_end": 30},
            {"prompt": "0.0000001", "utc_days": ["saturday", "sunday"]},
            {"prompt": "0.0000005", "min_prompt_tokens": 200000}
          ]
        }
      },
      {
        "name": "Novita | deepseek/deepseek-v3.2",
        "provider_name": "Novita",
        "tag": "novita",
        "quantization": null,
        "context_length": 64000,
        "max_completion_tokens": null,
        "max_prompt_tokens": 60000,
        "supported_parameters": [],
        "status": -2,
        "uptime_last_30m": null,
        "latency_last_30m": null,
        "throughput_last_30m": null,
        "pricing": {"prompt": "0.0000003", "completion": "0.0000005", "discount": 0}
      },
      {
        "name": "Blank | deepseek/deepseek-v3.2",
        "model_id": "deepseek/deepseek-v3.2",
        "provider_name": "Blank",
        "tag": "blank/int4",
        "quantization": "",
        "context_length": 32000,
        "status": 0,
        "uptime_last_30m": 97,
        "latency_last_30m": {"p50": 300, "p75": 500, "p90": 950, "p99": 2000},
        "throughput_last_30m": {"p50": 30, "p75": 25, "p90": 22, "p99": 10},
        "perf_last_30m_by_workload": {
          "text_generation": {"latency": {"p50": 310, "p75": 510, "p90": 990, "p99": 2000}}
        },
        "pricing": {"prompt": "0.0000002", "completion": "0.0000003"}
      }
    ]
  }
}`

type recordedRequest struct {
	method, path, authorization string
	hasAuthorization            bool
}

func fakeOpenRouter(t *testing.T, status int, body string) (*httptest.Server, *atomic.Pointer[recordedRequest], *atomic.Int64) {
	t.Helper()
	var last atomic.Pointer[recordedRequest]
	var count atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		_, hasAuth := r.Header["Authorization"]
		last.Store(&recordedRequest{
			method:           r.Method,
			path:             r.URL.EscapedPath(),
			authorization:    r.Header.Get("Authorization"),
			hasAuthorization: hasAuth,
		})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &last, &count
}

func TestListEndpointsSendsBearerAndParsesEveryField(t *testing.T) {
	srv, last, _ := fakeOpenRouter(t, http.StatusOK, endpointsFixture)
	client := NewClient(WithBaseURL(srv.URL+"/"), WithHTTPClient(srv.Client()))

	endpoints, err := client.ListEndpoints(context.Background(), "sk-or-test", "deepseek/deepseek-v3.2")
	if err != nil {
		t.Fatalf("ListEndpoints: %v", err)
	}

	req := last.Load()
	if req.method != http.MethodGet {
		t.Errorf("方法 = %s，期望 GET", req.method)
	}
	if req.path != "/api/v1/models/deepseek/deepseek-v3.2/endpoints" {
		t.Errorf("路径 = %s，期望 /api/v1/models/deepseek/deepseek-v3.2/endpoints", req.path)
	}
	if req.authorization != "Bearer sk-or-test" {
		t.Errorf("Authorization = %q，期望 %q", req.authorization, "Bearer sk-or-test")
	}

	if len(endpoints) != 3 {
		t.Fatalf("解析出 %d 个端点，期望 3", len(endpoints))
	}
	first := endpoints[0]
	if first.Name != "DeepInfra | deepseek/deepseek-v3.2" || first.ModelID != "deepseek/deepseek-v3.2" ||
		first.ProviderName != "DeepInfra" || first.Tag != "deepinfra/fp4/flex" {
		t.Errorf("标识字段 = %q %q %q %q", first.Name, first.ModelID, first.ProviderName, first.Tag)
	}
	if first.Quantization != "fp4" {
		t.Errorf("quantization = %q，期望转成小写的 fp4", first.Quantization)
	}
	if first.ContextLength != 163840 {
		t.Errorf("context_length = %d，期望 163840", first.ContextLength)
	}
	if first.MaxCompletionTokens == nil || *first.MaxCompletionTokens != 16384 {
		t.Errorf("max_completion_tokens = %v，期望 16384", first.MaxCompletionTokens)
	}
	if first.MaxPromptTokens != nil {
		t.Errorf("max_prompt_tokens = %v，期望 nil", *first.MaxPromptTokens)
	}
	if !slices.Equal(first.SupportedParameters, []string{"tools", "response_format", "max_tokens"}) {
		t.Errorf("supported_parameters = %v", first.SupportedParameters)
	}
	if first.Status != 0 {
		t.Errorf("status = %d，期望 0", first.Status)
	}
	if first.UptimeLast30m == nil || *first.UptimeLast30m != 99.5 {
		t.Errorf("uptime_last_30m = %v，期望 99.5", first.UptimeLast30m)
	}
	if first.LatencyLast30m == nil || *first.LatencyLast30m != (PercentileStats{P50: 0.4, P75: 0.6, P90: 0.8, P99: 2.1}) {
		t.Errorf("latency_last_30m = %+v", first.LatencyLast30m)
	}
	if first.ThroughputLast30m == nil || first.ThroughputLast30m.P90 != 41.5 {
		t.Errorf("throughput_last_30m = %+v，期望 p90=41.5", first.ThroughputLast30m)
	}
	pricing := first.Pricing
	if pricing.Prompt != "0.00000027" || pricing.Completion != "0.0000004" || pricing.Request != "0" ||
		pricing.InternalReasoning != "0.0000011" || pricing.Discount != "0.25" {
		t.Errorf("pricing = %+v", pricing)
	}
	if len(pricing.Overrides) != 3 {
		t.Fatalf("overrides 有 %d 项，期望 3", len(pricing.Overrides))
	}
	window := pricing.Overrides[0]
	if window.UTCStart == nil || *window.UTCStart != 1630 || window.UTCEnd == nil || *window.UTCEnd != 30 ||
		window.Prompt == nil || *window.Prompt != "0.000000135" || window.Completion == nil || *window.Completion != "0.0000002" {
		t.Errorf("overrides[0] = %+v", window)
	}
	weekend := pricing.Overrides[1]
	if weekend.UTCStart != nil || weekend.UTCEnd != nil || weekend.Completion != nil ||
		!slices.Equal(weekend.UTCDays, []string{"saturday", "sunday"}) {
		t.Errorf("overrides[1] = %+v，期望只有 utc_days 和 prompt", weekend)
	}
	tier := pricing.Overrides[2]
	if tier.MinPromptTokens == nil || *tier.MinPromptTokens != 200000 {
		t.Errorf("overrides[2].min_prompt_tokens = %v，期望 200000", tier.MinPromptTokens)
	}

	second := endpoints[1]
	if second.Quantization != QuantizationUnknown {
		t.Errorf("quantization 为 null 时 = %q，期望 unknown", second.Quantization)
	}
	if second.ModelID != "deepseek/deepseek-v3.2" {
		t.Errorf("端点缺 model_id 时 = %q，期望取 data.id", second.ModelID)
	}
	if second.Status != -2 || second.UptimeLast30m != nil || second.LatencyLast30m != nil || second.ThroughputLast30m != nil {
		t.Errorf("第二个端点 = %+v，期望 status=-2 且测速全空", second)
	}
	if second.MaxCompletionTokens != nil || second.MaxPromptTokens == nil || *second.MaxPromptTokens != 60000 {
		t.Errorf("第二个端点的容量 = %v / %v", second.MaxCompletionTokens, second.MaxPromptTokens)
	}
	if second.Pricing.Discount != "0" {
		t.Errorf("数字 0 的 discount 解析成 %q，期望 \"0\"", second.Pricing.Discount)
	}
	if endpoints[2].Quantization != QuantizationUnknown {
		t.Errorf("quantization 为空串时 = %q，期望 unknown", endpoints[2].Quantization)
	}
}

func TestLatencyP90MsPicksMillisecondSource(t *testing.T) {
	srv, _, _ := fakeOpenRouter(t, http.StatusOK, endpointsFixture)
	client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	endpoints, err := client.ListEndpoints(context.Background(), "sk-or-test", "deepseek/deepseek-v3.2")
	if err != nil {
		t.Fatalf("ListEndpoints: %v", err)
	}

	if got, ok := endpoints[0].LatencyP90Ms(); !ok || got != 812 {
		t.Errorf("latency 以秒计、workload 以毫秒计时 = %v（ok=%v），期望取 workload 的 812", got, ok)
	}
	if got, ok := endpoints[1].LatencyP90Ms(); ok {
		t.Errorf("latency_last_30m 为 null 时应当没有值，得到 %v", got)
	}
	if got, ok := endpoints[2].LatencyP90Ms(); !ok || got != 950 {
		t.Errorf("两处口径相同时 = %v（ok=%v），期望取 latency_last_30m 的 950", got, ok)
	}

	onlyLatency := Endpoint{LatencyLast30m: &PercentileStats{P90: 640}}
	if got, ok := onlyLatency.LatencyP90Ms(); !ok || got != 640 {
		t.Errorf("没有 workload 数据时 = %v（ok=%v），期望 640", got, ok)
	}
	atThreshold := Endpoint{
		LatencyLast30m:        &PercentileStats{P90: 2},
		PerfLast30mByWorkload: &PerfByWorkload{TextGeneration: &WorkloadPerf{Latency: &PercentileStats{P90: 1000}}},
	}
	if got, _ := atThreshold.LatencyP90Ms(); got != 1000 {
		t.Errorf("workload p90 正好是 500 倍时 = %v，期望 1000", got)
	}
	belowThreshold := atThreshold
	belowThreshold.PerfLast30mByWorkload = &PerfByWorkload{TextGeneration: &WorkloadPerf{Latency: &PercentileStats{P90: 999}}}
	if got, _ := belowThreshold.LatencyP90Ms(); got != 2 {
		t.Errorf("workload p90 不足 500 倍时 = %v，期望 2", got)
	}
}

func TestListEndpointsOmitsAuthorizationWithoutKey(t *testing.T) {
	srv, last, _ := fakeOpenRouter(t, http.StatusOK, `{"data":{"id":"a/b","endpoints":[]}}`)
	client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))

	endpoints, err := client.ListEndpoints(context.Background(), "", "a/b")
	if err != nil {
		t.Fatalf("ListEndpoints: %v", err)
	}
	if len(endpoints) != 0 {
		t.Errorf("解析出 %d 个端点，期望 0", len(endpoints))
	}
	if req := last.Load(); req.hasAuthorization {
		t.Errorf("没有密钥时不应发送 Authorization，得到 %q", req.authorization)
	}
}

func TestListEndpointsReportsUpstreamFailures(t *testing.T) {
	const secret = "sk-or-very-secret"
	cases := []struct {
		name     string
		status   int
		body     string
		wantText string
	}{
		{"密钥无效", http.StatusUnauthorized, `{"error":{"message":"No auth credentials found","code":401}}`, "401"},
		{"模型不存在", http.StatusNotFound, `{"error":{"message":"not found"}}`, "404"},
		{"上游故障", http.StatusBadGateway, `<html>bad gateway</html>`, "502"},
		{"响应不是 JSON", http.StatusOK, `<html>maintenance</html>`, "解析"},
		{"字段类型不符", http.StatusOK, `{"data":{"endpoints":[{"context_length":"big"}]}}`, "解析"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, _ := fakeOpenRouter(t, tc.status, tc.body)
			client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
			endpoints, err := client.ListEndpoints(context.Background(), secret, "deepseek/deepseek-v3.2")
			if err == nil {
				t.Fatalf("没有返回错误，得到 %d 个端点", len(endpoints))
			}
			if !strings.Contains(err.Error(), tc.wantText) || !strings.Contains(err.Error(), "deepseek/deepseek-v3.2") {
				t.Errorf("错误 = %q，期望提到 %s 和模型 ID", err, tc.wantText)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("错误信息泄露了密钥: %q", err)
			}
		})
	}
}

func TestListEndpointsRejectsBodiesOverEightMebibytes(t *testing.T) {
	const limit = 8 << 20
	const prefix, suffix = `{"data":{"endpoints":[{"tag":"acme/fp8"}]},"padding":"`, `"}`
	body := func(size int) string {
		return prefix + strings.Repeat("x", size-len(prefix)-len(suffix)) + suffix
	}
	const secret = "sk-or-very-secret"

	srv, _, _ := fakeOpenRouter(t, http.StatusOK, body(limit))
	client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	endpoints, err := client.ListEndpoints(context.Background(), secret, "deepseek/deepseek-v3.2")
	if err != nil || len(endpoints) != 1 {
		t.Fatalf("正好 8 MiB 的响应应当解析成功，得到 %d 个端点，err=%v", len(endpoints), err)
	}

	srv, _, _ = fakeOpenRouter(t, http.StatusOK, body(limit+1))
	client = NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	endpoints, err = client.ListEndpoints(context.Background(), secret, "deepseek/deepseek-v3.2")
	if err == nil {
		t.Fatalf("8 MiB 加 1 字节的响应没有返回错误，得到 %d 个端点", len(endpoints))
	}
	if !strings.Contains(err.Error(), "超过") || !strings.Contains(err.Error(), "deepseek/deepseek-v3.2") {
		t.Errorf("错误 = %q，期望说明响应超过上限并带上模型 ID", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("错误信息泄露了密钥: %q", err)
	}
}

func TestListEndpointsRejectsMalformedModelIDWithoutRequest(t *testing.T) {
	srv, _, count := fakeOpenRouter(t, http.StatusOK, `{"data":{"endpoints":[]}}`)
	client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	for _, modelID := range []string{"", "deepseek", "/slug", "author/", "a/b/c", "a /b", "a/b\n"} {
		if _, err := client.ListEndpoints(context.Background(), "sk-or-test", modelID); err == nil {
			t.Errorf("模型 ID %q 应当被拒绝", modelID)
		}
	}
	if got := count.Load(); got != 0 {
		t.Errorf("不合法的模型 ID 发出了 %d 个请求，期望 0", got)
	}
}

func TestListEndpointsEscapesPathSegments(t *testing.T) {
	srv, last, _ := fakeOpenRouter(t, http.StatusOK, `{"data":{"endpoints":[]}}`)
	client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	if _, err := client.ListEndpoints(context.Background(), "sk-or-test", "auth?or/slug#x:free"); err != nil {
		t.Fatalf("ListEndpoints: %v", err)
	}
	if got := last.Load().path; got != "/api/v1/models/auth%3For/slug%23x:free/endpoints" {
		t.Errorf("路径 = %s，期望 ? 和 # 被转义", got)
	}
}

func TestListEndpointsHonoursContextCancellation(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithCancel(context.Background())
	client := NewClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	errc := make(chan error, 1)
	go func() {
		_, err := client.ListEndpoints(ctx, "sk-or-test", "a/b")
		errc <- err
	}()
	cancel()
	select {
	case err := <-errc:
		if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
			t.Errorf("取消后的错误 = %v，期望包含 context canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("取消 context 后 ListEndpoints 没有返回")
	}
}

func TestNewClientDefaults(t *testing.T) {
	client := NewClient()
	if client.baseURL != "https://openrouter.ai" {
		t.Errorf("默认 BaseURL = %q，期望 https://openrouter.ai", client.baseURL)
	}
	if client.httpClient == nil || client.httpClient.Timeout <= 0 {
		t.Error("默认 http.Client 应当带超时")
	}
}
