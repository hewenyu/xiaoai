package proxy

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strings"
	"testing"

	"github.com/hewenyu/xiaoai/internal/openrouter"
	"github.com/hewenyu/xiaoai/internal/router"
)

const (
	plainBadRequest    = `{"error":{"code":400,"message":"messages: at least one message is required"}}`
	providerBadRequest = `{"error":{"code":400,"message":"Provider returned error","metadata":{"provider_name":"P1 Cloud","raw":"bad sampler"}}}`
	anthropic503       = `{"type":"error","error":{"type":"overloaded_error","message":"%s"}}`
)

func aboveRedLine(s *setup) {
	s.endpoints = []openrouter.Endpoint{endpoint("p1", "fp8", 60, 60), endpoint("p2", "fp8", 51, 10)}
}

func TestEmptyPoolReturns503WithoutCallingUpstream(t *testing.T) {
	cases := []struct {
		name      string
		tweak     func(*setup)
		path      string
		body      string
		wantBody  string
		wantError string
	}{
		{"messages 全部超红线", aboveRedLine, "/v1/messages", messagesBody,
			`{"type":"error","error":{"type":"overloaded_error","message":"没有低于红线的可用端点"}}`, "没有低于红线的可用端点"},
		{"responses 全部超红线", aboveRedLine, "/v1/responses", responsesBody,
			`{"error":{"message":"没有低于红线的可用端点","type":"budget_circuit_breaker","code":"no_discounted_endpoint"}}`, "没有低于红线的可用端点"},
		{"messages 未配置上游密钥", func(s *setup) { s.global.OpenRouterAPIKey = "" }, "/v1/messages", messagesBody,
			`{"type":"error","error":{"type":"overloaded_error","message":"未配置 OpenRouter 密钥"}}`, "未配置 OpenRouter 密钥"},
		{"responses 未配置上游密钥", func(s *setup) { s.global.OpenRouterAPIKey = "" }, "/v1/responses", responsesBody,
			`{"error":{"message":"未配置 OpenRouter 密钥","type":"budget_circuit_breaker","code":"no_discounted_endpoint"}}`, "未配置 OpenRouter 密钥"},
		{"路由组停用", func(s *setup) { s.group.Enabled = false }, "/v1/messages", messagesBody,
			`{"type":"error","error":{"type":"overloaded_error","message":"路由组已停用"}}`, "路由组已停用"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.tweak)

			rec := h.post(tc.path, tc.body)

			expectStatus(t, rec, http.StatusServiceUnavailable)
			if got := rec.Body.String(); got != tc.wantBody {
				t.Errorf("响应体 = %s，期望 %s", got, tc.wantBody)
			}
			expectHeader(t, rec, headerContentType, "application/json")
			expectHeader(t, rec, headerGroup, groupAlias)
			expectHeader(t, rec, headerAttempted, "0")
			expectHeader(t, rec, headerFailReason, "empty_pool")
			if got := h.upstream.tags(); len(got) != 0 {
				t.Errorf("上游收到 %d 个请求 %v，期望 0 个", len(got), got)
			}
			log := h.lastLog()
			if log.Outcome != "empty_pool" || log.StatusCode != http.StatusServiceUnavailable || log.Attempts != 0 || log.Error != tc.wantError {
				t.Errorf("审计日志 = %+v", log)
			}
		})
	}
}

func TestUnknownModelAndWrongProtocolReturn404(t *testing.T) {
	h := newHarness(t, func(s *setup) { s.group.Protocol = router.ProtocolMessages })

	unknown := h.post("/v1/messages", `{"model":"no-such-alias","messages":[]}`)
	expectStatus(t, unknown, http.StatusNotFound)
	expectJSON(t, unknown.Body.Bytes(), `{"type":"error","error":{"type":"not_found_error","message":"虚拟模型不存在"}}`)

	mismatch := h.post("/v1/responses", responsesBody)
	expectStatus(t, mismatch, http.StatusNotFound)
	expectJSON(t, mismatch.Body.Bytes(), `{"error":{"message":"路由组不支持该协议","type":"invalid_request_error","code":"model_not_found"}}`)

	if got := h.upstream.tags(); len(got) != 0 {
		t.Errorf("上游收到 %v，期望 0 个请求", got)
	}
}

func TestClientLevel4xxPassesThroughWithoutPoisoningThePool(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		upstream string
		want     string
	}{
		{"400 合法 JSON 原样透传", http.StatusBadRequest, plainBadRequest, plainBadRequest},
		{"422 provider_name 为空串", http.StatusUnprocessableEntity,
			`{"error":{"message":"bad","metadata":{"provider_name":""}}}`, `{"error":{"message":"bad","metadata":{"provider_name":""}}}`},
		{"413 非 JSON 包装成本协议错误", http.StatusRequestEntityTooLarge, "<html>too large</html>",
			`{"type":"error","error":{"type":"invalid_request_error","message":"上游拒绝了请求，状态码 413"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.upstream.on("p1", respond(tc.status, tc.upstream))

			rec := h.post("/v1/messages", messagesBody)

			expectStatus(t, rec, tc.status)
			if got := rec.Body.String(); got != tc.want {
				t.Errorf("响应体 = %s，期望 %s", got, tc.want)
			}
			expectHeader(t, rec, headerFailReason, "client_error")
			expectHeader(t, rec, headerAttempted, "1")
			if got := len(h.cooldowns()); got != 0 {
				t.Errorf("冷却池大小 = %d，期望 0：%v", got, h.cooldowns())
			}
			if got := h.upstream.tags(); len(got) != 1 {
				t.Errorf("上游请求 = %v，期望只请求 p1 一次", got)
			}
			if log := h.lastLog(); log.Outcome != "client_error" || log.StatusCode != tc.status {
				t.Errorf("审计日志 = %+v", log)
			}
		})
	}
}

func TestResponsesClientLevel4xxWrapsNonJSON(t *testing.T) {
	h := newHarness(t)
	h.upstream.on("p1", respond(http.StatusUnsupportedMediaType, "nope"))

	rec := h.post("/v1/responses", responsesBody)

	expectStatus(t, rec, http.StatusUnsupportedMediaType)
	expectJSON(t, rec.Body.Bytes(), `{"error":{"message":"上游拒绝了请求，状态码 415","type":"invalid_request_error","code":"upstream_rejected"}}`)
	h.expectCooldowns(nil)
}

func TestProviderLevelFailuresCoolDownAndFailOver(t *testing.T) {
	cases := []struct {
		name   string
		script http.HandlerFunc
		reason string
	}{
		{"带 provider_name 的 400", respond(http.StatusBadRequest, providerBadRequest), "upstream_status_400"},
		{"带 provider_name 的 403", respond(http.StatusForbidden, providerBadRequest), "upstream_status_403"},
		{"408", respond(http.StatusRequestTimeout, plainBadRequest), "upstream_status_408"},
		{"429", respond(http.StatusTooManyRequests, plainBadRequest), "upstream_status_429"},
		{"500", respond(http.StatusInternalServerError, `oops`), "upstream_status_500"},
		{"503", respond(http.StatusServiceUnavailable, plainBadRequest), "upstream_status_503"},
		{"204", respond(http.StatusNoContent, ""), "upstream_status_204"},
		{"302 不跟随重定向", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		}, "upstream_status_302"},
		{"连接被掐断", func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}, reasonUpstreamIO},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.upstream.on("p1", tc.script)
			h.upstream.on("p2", sse(messageStream("p2")...))

			rec := h.post("/v1/messages", messagesBody)

			expectStatus(t, rec, http.StatusOK)
			expectHeader(t, rec, headerHop, "1")
			expectHeader(t, rec, headerProvider, "p2")
			if got := rec.Body.String(); got != strings.Join(messageStream("p2"), "") {
				t.Errorf("下游收到的流不是顺位 2 的流：%s", got)
			}
			h.expectCooldowns(map[router.EndpointKey]string{key("p1", "fp8"): tc.reason})
			if got := h.upstream.tags(); len(got) != 2 || got[0] != "p1" || got[1] != "p2" {
				t.Errorf("上游请求 = %v，期望 [p1 p2]", got)
			}
		})
	}
}

func TestAccountLevelErrorsReturn502WithoutRetry(t *testing.T) {
	cases := []struct {
		status     int
		path, body string
		want       string
	}{
		{http.StatusUnauthorized, "/v1/messages", messagesBody,
			`{"type":"error","error":{"type":"api_error","message":"OpenRouter 账号被拒绝，上游状态码 401"}}`},
		{http.StatusPaymentRequired, "/v1/messages", messagesBody,
			`{"type":"error","error":{"type":"api_error","message":"OpenRouter 账号被拒绝，上游状态码 402"}}`},
		{http.StatusUnauthorized, "/v1/responses", responsesBody,
			`{"error":{"message":"OpenRouter 账号被拒绝，上游状态码 401","type":"upstream_error","code":"upstream_account_error"}}`},
		{http.StatusPaymentRequired, "/v1/responses", responsesBody,
			`{"error":{"message":"OpenRouter 账号被拒绝，上游状态码 402","type":"upstream_error","code":"upstream_account_error"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.path+http.StatusText(tc.status), func(t *testing.T) {
			h := newHarness(t)
			h.upstream.on("p1", respond(tc.status, `{"error":{"message":"No auth credentials found","metadata":{"provider_name":"P1"}}}`))

			rec := h.post(tc.path, tc.body)

			expectStatus(t, rec, http.StatusBadGateway)
			if got := rec.Body.String(); got != tc.want {
				t.Errorf("响应体 = %s，期望 %s", got, tc.want)
			}
			expectHeader(t, rec, headerFailReason, "upstream_account_error")
			h.expectCooldowns(nil)
			if got := h.upstream.tags(); len(got) != 1 {
				t.Errorf("上游请求 = %v，期望只请求一次、不重试", got)
			}
		})
	}
}

func TestUpstream404MovesOnWithoutCooldown(t *testing.T) {
	h := newHarness(t)
	h.upstream.on("p1", respond(http.StatusNotFound, `{"error":{"message":"No endpoints found","metadata":{"provider_name":"P1"}}}`))
	h.upstream.on("p2", sse(messageStream("p2")...))

	rec := h.post("/v1/messages", messagesBody)

	expectStatus(t, rec, http.StatusOK)
	expectHeader(t, rec, headerHop, "1")
	h.expectCooldowns(nil)
}

func TestAllCandidatesFailedReturns503(t *testing.T) {
	for _, tc := range []struct{ path, body, want string }{
		{"/v1/messages", messagesBody,
			`{"type":"error","error":{"type":"overloaded_error","message":"全部候选端点失败，最后一次: upstream_status_404"}}`},
		{"/v1/responses", responsesBody,
			`{"error":{"message":"全部候选端点失败，最后一次: upstream_status_404","type":"budget_circuit_breaker","code":"all_candidates_failed"}}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			h := newHarness(t)
			h.upstream.on("p1", respond(http.StatusInternalServerError, "boom"))
			h.upstream.on("p2", respond(http.StatusTooManyRequests, "slow down"))
			h.upstream.on("p3", respond(http.StatusNotFound, "gone"))

			rec := h.post(tc.path, tc.body)

			expectStatus(t, rec, http.StatusServiceUnavailable)
			if got := rec.Body.String(); got != tc.want {
				t.Errorf("响应体 = %s，期望 %s", got, tc.want)
			}
			expectHeader(t, rec, headerGroup, groupAlias)
			expectHeader(t, rec, headerAttempted, "3")
			expectHeader(t, rec, headerFailReason, "all_candidates_failed")
			h.expectCooldowns(map[router.EndpointKey]string{
				key("p1", "fp8"):  "upstream_status_500",
				key("p2", "fp16"): "upstream_status_429",
			})
			if log := h.lastLog(); log.Outcome != "all_candidates_failed" || log.Attempts != 3 {
				t.Errorf("审计日志 = %+v", log)
			}
		})
	}
}

func TestBufferedResponses(t *testing.T) {
	const okBody = `{"id":"msg_1","type":"message","content":[{"type":"text","text":"hi"}],"usage":{"input_tokens":3,"output_tokens":2}}`
	nonStream := strings.Replace(messagesBody, `"stream":true`, `"stream":false`, 1)

	t.Run("前导保活空白后的合法 JSON 被提交", func(t *testing.T) {
		h := newHarness(t)
		h.upstream.on("p1", respond(http.StatusOK, "\n\n  \n"+okBody+"\n"))

		rec := h.post("/v1/messages", nonStream)

		expectStatus(t, rec, http.StatusOK)
		if got := rec.Body.String(); got != okBody {
			t.Errorf("响应体 = %q，期望 %q", got, okBody)
		}
		expectHeader(t, rec, headerHop, "0")
		expectHeader(t, rec, headerContentType, "application/json")
		h.expectCooldowns(nil)
		if log := h.lastLog(); log.Outcome != outcomeSuccess || log.PromptTokens != 3 || log.CompletionTokens != 2 || log.Stream {
			t.Errorf("审计日志 = %+v", log)
		}
	})

	failures := []struct {
		name, body, reason string
	}{
		{"顶层 error", `{"error":{"message":"provider down","code":502}}`, reasonErrorBody},
		{"type 为 error", `{"type":"error","error":null}`, reasonErrorBody},
		{"status 为 failed", `{"id":"resp_1","status":"failed","error":null}`, reasonErrorBody},
		{"不是 JSON", `<html>bad gateway</html>`, reasonInvalidBody},
		{"JSON 数组", `[1,2]`, reasonInvalidBody},
		{"空响应体", "\n\n", reasonInvalidBody},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.upstream.on("p1", respond(http.StatusOK, tc.body))
			h.upstream.on("p2", respond(http.StatusOK, okBody))

			rec := h.post("/v1/messages", nonStream)

			expectStatus(t, rec, http.StatusOK)
			if got := rec.Body.String(); got != okBody {
				t.Errorf("响应体 = %q，期望顺位 2 的 %q", got, okBody)
			}
			expectHeader(t, rec, headerHop, "1")
			h.expectCooldowns(map[router.EndpointKey]string{key("p1", "fp8"): tc.reason})
		})
	}

	t.Run("响应体迟迟不来时超时升舱", func(t *testing.T) {
		h := newHarness(t)
		sent := make(chan struct{})
		h.upstream.on("p1", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("\n"))
			w.(http.Flusher).Flush()
			close(sent)
			h.upstream.hold(r)
		})
		h.upstream.on("p2", respond(http.StatusOK, okBody))
		go func() {
			<-sent
			h.clock.await(t, testTTFT, 1).fire()
		}()

		rec := h.post("/v1/messages", nonStream)

		expectStatus(t, rec, http.StatusOK)
		expectHeader(t, rec, headerHop, "1")
		h.expectCooldowns(map[router.EndpointKey]string{key("p1", "fp8"): reasonTTFTTimeout})
	})
}

func TestGzipFromUpstreamIsDecodedByTransport(t *testing.T) {
	h := newHarness(t)
	const okBody = `{"id":"resp_1","status":"completed","output":[]}`
	h.upstream.on("p1", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept-Encoding"); got != "gzip" {
			t.Errorf("上游收到的 Accept-Encoding = %q，期望由 Transport 协商的 gzip", got)
		}
		var compressed bytes.Buffer
		zw := gzip.NewWriter(&compressed)
		_, _ = zw.Write([]byte(okBody))
		_ = zw.Close()
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(compressed.Bytes())
	})

	rec := h.post("/v1/responses", `{"model":"sonnet-cheap","input":"hi"}`, "Accept-Encoding", "br, gzip")

	expectStatus(t, rec, http.StatusOK)
	if got := rec.Body.String(); got != okBody {
		t.Errorf("响应体 = %q，期望解压后的 %q", got, okBody)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Errorf("下游响应带了 Content-Encoding %q", got)
	}
}

func TestDiscountAndPriceHeaderFormat(t *testing.T) {
	cases := []struct {
		prompt, completion     float64
		fee                    float64
		discount, priceIn, out string
	}{
		{28, 28, 1, "0.28", "28.00", "28.00"},
		{27.5, 27.5, 1, "0.275", "27.50", "27.50"},
		{30, 30, 1, "0.30", "30.00", "30.00"},
		{12.3456, 12.3456, 1, "0.1235", "12.3456", "12.3456"},
		{20, 40, 1.055, "0.2532", "21.10", "42.20"},
	}
	for _, tc := range cases {
		t.Run(tc.discount, func(t *testing.T) {
			h := newHarness(t, func(s *setup) {
				s.global.FeeMultiplier = tc.fee
				s.endpoints = []openrouter.Endpoint{endpoint("p1", "fp8", tc.prompt, tc.completion)}
			})
			h.upstream.on("p1", sse(messageStream("p1")...))

			rec := h.post("/v1/messages", messagesBody)

			expectStatus(t, rec, http.StatusOK)
			expectHeader(t, rec, headerDiscount, tc.discount)
			expectHeader(t, rec, headerPriceIn, tc.priceIn)
			expectHeader(t, rec, headerPriceOut, tc.out)
		})
	}
}
