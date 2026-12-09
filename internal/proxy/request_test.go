package proxy

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hewenyu/xiaoai/internal/openrouter"
)

const (
	anthropic401 = `{"type":"error","error":{"type":"authentication_error","message":"密钥缺失或不正确"}}`
	openAI401    = `{"error":{"message":"密钥缺失或不正确","type":"invalid_request_error","code":"invalid_api_key"}}`
)

func TestInboundAuthentication(t *testing.T) {
	cases := []struct {
		name    string
		method  string
		path    string
		body    string
		headers []string
		status  int
		want    string
	}{
		{"messages 的 x-api-key", "POST", "/v1/messages", messagesBody, []string{"x-api-key", internalKey}, 200, ""},
		{"messages 的 Bearer", "POST", "/v1/messages", messagesBody, []string{"Authorization", "Bearer " + internalKey}, 200, ""},
		{"messages 的 bearer 小写", "POST", "/v1/messages", messagesBody, []string{"Authorization", "bearer " + internalKey}, 200, ""},
		{"messages 带了错误的 x-api-key 时不看 Bearer", "POST", "/v1/messages", messagesBody,
			[]string{"x-api-key", "wrong", "Authorization", "Bearer " + internalKey}, 401, anthropic401},
		{"messages 没有凭据", "POST", "/v1/messages", messagesBody, nil, 401, anthropic401},
		{"messages 的 Bearer 错误", "POST", "/v1/messages", messagesBody, []string{"Authorization", "Bearer nope"}, 401, anthropic401},
		{"messages 的 Basic", "POST", "/v1/messages", messagesBody, []string{"Authorization", "Basic " + internalKey}, 401, anthropic401},
		{"responses 的 Bearer", "POST", "/v1/responses", responsesBody, []string{"Authorization", "Bearer " + internalKey}, 200, ""},
		{"responses 不接受 x-api-key", "POST", "/v1/responses", responsesBody, []string{"x-api-key", internalKey}, 401, openAI401},
		{"responses 没有凭据", "POST", "/v1/responses", responsesBody, nil, 401, openAI401},
		{"models 的 Bearer", "GET", "/v1/models", "", []string{"Authorization", "Bearer " + internalKey}, 200, ""},
		{"models 的 x-api-key", "GET", "/v1/models", "", []string{"x-api-key", internalKey}, 200, ""},
		{"models 没有凭据", "GET", "/v1/models", "", nil, 401, openAI401},
		{"models 的 x-api-key 错误", "GET", "/v1/models", "", []string{"x-api-key", "wrong"}, 401, anthropic401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.upstream.on("p1", sse(messageStream("p1")...))
			if tc.path == "/v1/responses" {
				h.upstream.on("p1", sse(responseStream("p1")...))
			}
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			for i := 0; i+1 < len(tc.headers); i += 2 {
				req.Header.Set(tc.headers[i], tc.headers[i+1])
			}

			rec := h.serve(req)

			expectStatus(t, rec, tc.status)
			if tc.status != http.StatusUnauthorized {
				return
			}
			if got := rec.Body.String(); got != tc.want {
				t.Errorf("响应体 = %s，期望 %s", got, tc.want)
			}
			if got := h.upstream.tags(); len(got) != 0 {
				t.Errorf("鉴权失败后上游仍收到请求 %v", got)
			}
		})
	}
}

func TestModelsListsActiveAliases(t *testing.T) {
	h := newHarness(t)
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+internalKey)

	rec := h.serve(req)

	expectStatus(t, rec, http.StatusOK)
	want := `{"object":"list","data":[{"id":"sonnet-cheap","object":"model","created":1796817600,"owned_by":"or-arbiter"}]}`
	if got := rec.Body.String(); got != want {
		t.Errorf("响应体 = %s，期望 %s", got, want)
	}

	for name, tweak := range map[string]func(*setup){
		"没有可用模型":  aboveRedLine,
		"未配置上游密钥": func(s *setup) { s.global.OpenRouterAPIKey = "" },
	} {
		empty := newHarness(t, tweak)
		rec = empty.serve(req.Clone(req.Context()))
		expectStatus(t, rec, http.StatusOK)
		if got, want := rec.Body.String(), `{"object":"list","data":[]}`; got != want {
			t.Errorf("%s时响应体 = %s，期望 %s", name, got, want)
		}
	}
}

func TestInvalidRequestsAreRejectedBeforeRouting(t *testing.T) {
	cases := []struct {
		name   string
		path   string
		body   string
		status int
		want   string
	}{
		{"messages 非法 JSON", "/v1/messages", `{"model":`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"请求体不合法: 不是 JSON 对象"}}`},
		{"responses 非法 JSON", "/v1/responses", `not json`, 400,
			`{"error":{"message":"请求体不合法: 不是 JSON 对象","type":"invalid_request_error","code":"invalid_request"}}`},
		{"顶层是数组", "/v1/messages", `[]`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"请求体不合法: 不是 JSON 对象"}}`},
		{"缺少 model", "/v1/messages", `{"messages":[]}`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"请求体不合法: 顶层 model 必须是非空字符串"}}`},
		{"model 为空串", "/v1/responses", `{"model":"","input":"x"}`, 400,
			`{"error":{"message":"请求体不合法: 顶层 model 必须是非空字符串","type":"invalid_request_error","code":"invalid_request"}}`},
		{"model 不是字符串", "/v1/messages", `{"model":7}`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"请求体不合法: 顶层 model 必须是非空字符串"}}`},
		{"max_tokens 为负", "/v1/messages", `{"model":"sonnet-cheap","max_tokens":-1}`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"请求体不合法: max_tokens 必须是不为负的整数"}}`},
		{"max_output_tokens 为负", "/v1/responses", `{"model":"sonnet-cheap","max_output_tokens":-5}`, 400,
			`{"error":{"message":"请求体不合法: max_output_tokens 必须是不为负的整数","type":"invalid_request_error","code":"invalid_request"}}`},
		{"max_tokens 是字符串", "/v1/messages", `{"model":"sonnet-cheap","max_tokens":"many"}`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"请求体不合法: max_tokens 必须是不为负的整数"}}`},
		{"max_tokens 是空串", "/v1/messages", `{"model":"sonnet-cheap","max_tokens":""}`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"请求体不合法: max_tokens 必须是不为负的整数"}}`},
		{"max_tokens 是空数组", "/v1/messages", `{"model":"sonnet-cheap","max_tokens": [] }`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"请求体不合法: max_tokens 必须是不为负的整数"}}`},
		{"max_tokens 是空对象", "/v1/messages", `{"model":"sonnet-cheap","max_tokens":{}}`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"请求体不合法: max_tokens 必须是不为负的整数"}}`},
		{"max_tokens 是小数", "/v1/messages", `{"model":"sonnet-cheap","max_tokens":1.5}`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"请求体不合法: max_tokens 必须是不为负的整数"}}`},
		{"max_tokens 是布尔值", "/v1/messages", `{"model":"sonnet-cheap","max_tokens":true}`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"请求体不合法: max_tokens 必须是不为负的整数"}}`},
		{"max_output_tokens 是空串", "/v1/responses", `{"model":"sonnet-cheap","max_output_tokens":""}`, 400,
			`{"error":{"message":"请求体不合法: max_output_tokens 必须是不为负的整数","type":"invalid_request_error","code":"invalid_request"}}`},
		{"max_output_tokens 是空数组", "/v1/responses", `{"model":"sonnet-cheap","max_output_tokens":[]}`, 400,
			`{"error":{"message":"请求体不合法: max_output_tokens 必须是不为负的整数","type":"invalid_request_error","code":"invalid_request"}}`},
		{"max_output_tokens 是空对象", "/v1/responses", `{"model":"sonnet-cheap","max_output_tokens":{}}`, 400,
			`{"error":{"message":"请求体不合法: max_output_tokens 必须是不为负的整数","type":"invalid_request_error","code":"invalid_request"}}`},
		{"stream 不是布尔值", "/v1/messages", `{"model":"sonnet-cheap","stream":"yes"}`, 400,
			`{"type":"error","error":{"type":"invalid_request_error","message":"请求体不合法: stream 必须是布尔值"}}`},
		{"messages 超过 32 MiB", "/v1/messages", `{"model":"sonnet-cheap","pad":"` + strings.Repeat("x", maxRequestBodyBytes) + `"}`, 413,
			`{"type":"error","error":{"type":"request_too_large","message":"请求体超过 32 MiB"}}`},
		{"responses 超过 32 MiB", "/v1/responses", `{"model":"sonnet-cheap","pad":"` + strings.Repeat("x", maxRequestBodyBytes) + `"}`, 413,
			`{"error":{"message":"请求体超过 32 MiB","type":"invalid_request_error","code":"request_too_large"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)

			rec := h.post(tc.path, tc.body)

			expectStatus(t, rec, tc.status)
			if got := rec.Body.String(); got != tc.want {
				t.Errorf("响应体 = %s，期望 %s", got, tc.want)
			}
			if got := h.upstream.tags(); len(got) != 0 {
				t.Errorf("上游收到 %v，期望 0 个请求", got)
			}
		})
	}
}

func TestUpstreamRequestIsLockedSanitizedAndOtherwiseUntouched(t *testing.T) {
	const (
		thinking = `{"type": "enabled",  "budget_tokens": 1.0e3}`
		system   = `[{"type":"text","text":"<be brief> & 中文","cache_control":{"type":"ephemeral"}}]`
		messages = `[ {"role":"user","content":[{"type":"text","text":"1 < 2 && 3 > 2"}]} ]`
		unknown  = `{"nested":[1,  2.50, {"a":"<b>&<"}], "big": 12345678901234567890}`
		tools    = `[{"name":"get_weather","input_schema":{"type":"object"}}]`
	)
	body := `{"zz_future_field": ` + unknown + `, "model":"sonnet-cheap", "max_tokens": 512, "stream": true,
  "system": ` + system + `, "messages": ` + messages + `, "tools": ` + tools + `, "thinking": ` + thinking + `,
  "models":["evil/full-price"], "route":"fallback", "fallbacks":["evil/other"],
  "provider":{"order":["expensive"],"allow_fallbacks":true,"max_price":{"prompt":999}},
  "session_id":"body-session"}`

	h := newHarness(t)
	h.upstream.on("p1", respond(http.StatusInternalServerError, "boom"))
	h.upstream.on("p2", respond(http.StatusBadGateway, "boom"))
	h.upstream.on("p3", sse(messageStream("p3")...))
	req := h.request("/v1/messages", body,
		"Accept-Encoding", "br, gzip",
		"x-api-key", internalKey,
		"anthropic-version", "2023-06-01",
		"anthropic-beta", "prompt-caching-2024-07-31",
		"anthropic-beta", "interleaved-thinking-2025-05-14",
		"OpenAI-Beta", "responses=v1",
		"HTTP-Referer", "https://app.example",
		"X-Title", "My App",
		"Connection", "keep-alive, X-Hop-Custom",
		"X-Hop-Custom", "secret-hop",
		"Keep-Alive", "timeout=5",
		"Proxy-Authorization", "Basic abc",
		"TE", "trailers",
		"Cookie", "sid=1",
	)

	rec := h.serve(req)

	expectStatus(t, rec, http.StatusOK)
	expectHeader(t, rec, headerHop, "2")
	captured := h.upstream.captured()
	if len(captured) != 3 {
		t.Fatalf("上游收到 %d 个请求，期望 3 个", len(captured))
	}
	wantProvider := []string{
		`{"only":["p1"],"allow_fallbacks":false,"quantizations":["fp8"],"require_parameters":true,"data_collection":"deny","max_price":{"prompt":50,"completion":50,"request":0}}`,
		`{"only":["p2"],"allow_fallbacks":false,"quantizations":["fp16"],"require_parameters":true,"data_collection":"deny","max_price":{"prompt":50,"completion":50,"request":0}}`,
		`{"only":["p3"],"allow_fallbacks":false,"require_parameters":true,"data_collection":"deny","max_price":{"prompt":50,"completion":50,"request":0}}`,
	}
	for i, got := range captured {
		if got.path != "/api/v1/messages" {
			t.Errorf("第 %d 次上游路径 = %q，期望 /api/v1/messages", i, got.path)
		}
		header := got.header
		if enc := header.Get("Accept-Encoding"); enc != "gzip" {
			t.Errorf("第 %d 次 Accept-Encoding = %q，期望只有 Transport 自己协商的 gzip", i, enc)
		}
		for _, name := range []string{"X-Api-Key", "X-Hop-Custom", "Keep-Alive", "Proxy-Authorization", "Te", "Cookie"} {
			if values := header.Values(name); len(values) != 0 {
				t.Errorf("第 %d 次上游请求带了 %s: %v", i, name, values)
			}
		}
		if auth := header.Values("Authorization"); !slices.Equal(auth, []string{"Bearer " + openRouterKey}) {
			t.Errorf("第 %d 次 Authorization = %v，期望只有 OpenRouter 密钥", i, auth)
		}
		for _, value := range header {
			if strings.Contains(strings.Join(value, " "), internalKey) {
				t.Errorf("第 %d 次上游请求头里出现了 INTERNAL_API_KEY", i)
			}
		}
		for name, want := range map[string][]string{
			"Anthropic-Version": {"2023-06-01"},
			"Anthropic-Beta":    {"prompt-caching-2024-07-31", "interleaved-thinking-2025-05-14"},
			"Openai-Beta":       {"responses=v1"},
			"Http-Referer":      {"https://app.example"},
			"X-Title":           {"My App"},
			"Content-Type":      {"application/json"},
		} {
			if values := header.Values(name); !slices.Equal(values, want) {
				t.Errorf("第 %d 次 %s = %v，期望 %v", i, name, values, want)
			}
		}

		var fields map[string]json.RawMessage
		if err := json.Unmarshal(got.body, &fields); err != nil {
			t.Fatalf("第 %d 次上游请求体不是 JSON 对象：%v", i, err)
		}
		for name, want := range map[string]string{
			"zz_future_field": unknown,
			"system":          system,
			"messages":        messages,
			"tools":           tools,
			"thinking":        thinking,
			"max_tokens":      "512",
			"stream":          "true",
			"model":           `"acme/alpha"`,
			"session_id":      `"body-session"`,
			"provider":        wantProvider[i],
		} {
			if raw := string(fields[name]); raw != want {
				t.Errorf("第 %d 次上游请求体的 %s =\n%s\n期望逐字节等于\n%s", i, name, raw, want)
			}
		}
		for _, name := range []string{"models", "route", "fallbacks"} {
			if _, present := fields[name]; present {
				t.Errorf("第 %d 次上游请求体仍带 %s", i, name)
			}
		}
		if len(fields) != 10 {
			t.Errorf("第 %d 次上游请求体有 %d 个顶层字段，期望 10 个：%s", i, len(fields), got.body)
		}
	}
}

func TestResponsesBodyIsPassedThroughToResponsesEndpoint(t *testing.T) {
	const (
		input     = `[{"role":"user","content":[{"type":"input_text","text":"a <tag> & more"}]}]`
		reasoning = `{ "effort" : "high" }`
	)
	body := `{"model":"sonnet-cheap","stream":true,"instructions":"be terse","input":` + input + `,"reasoning":` + reasoning + `,"prompt_cache_key":"cache-key-7"}`
	h := newHarness(t)
	h.upstream.on("p1", sse(responseStream("p1")...))

	rec := h.post("/v1/responses", body)

	expectStatus(t, rec, http.StatusOK)
	got := h.upstream.captured()[0]
	if got.path != "/api/v1/responses" {
		t.Errorf("上游路径 = %q", got.path)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(got.body, &fields); err != nil {
		t.Fatalf("上游请求体：%v", err)
	}
	for name, want := range map[string]string{
		"input":            input,
		"reasoning":        reasoning,
		"instructions":     `"be terse"`,
		"prompt_cache_key": `"cache-key-7"`,
		"session_id":       `"cache-key-7"`,
		"model":            `"acme/alpha"`,
	} {
		if raw := string(fields[name]); raw != want {
			t.Errorf("上游请求体的 %s = %s，期望 %s", name, raw, want)
		}
	}
}

func TestSessionIDSourcesAndFingerprint(t *testing.T) {
	fingerprint := func(system, first string) string {
		sum := sha256.Sum256([]byte(system + "\x00" + first))
		return hex.EncodeToString(sum[:])
	}
	long := strings.Repeat("s", 300)
	longSum := sha256.Sum256([]byte(long))
	cases := []struct {
		name    string
		path    string
		body    string
		headers []string
		want    string
	}{
		{"X-Session-ID 优先", "/v1/messages",
			`{"model":"sonnet-cheap","session_id":"from-body","prompt_cache_key":"pck","metadata":{"user_id":"u1"},"messages":[]}`,
			[]string{"X-Session-ID", "from-header"}, "from-header"},
		{"Session-Id 头", "/v1/messages", `{"model":"sonnet-cheap","session_id":"from-body","messages":[]}`,
			[]string{"Session-Id", "alt-header"}, "alt-header"},
		{"顶层 session_id", "/v1/messages",
			`{"model":"sonnet-cheap","session_id":"from-body","prompt_cache_key":"pck","metadata":{"user_id":"u1"},"messages":[]}`, nil, "from-body"},
		{"prompt_cache_key", "/v1/responses", `{"model":"sonnet-cheap","prompt_cache_key":"pck","metadata":{"user_id":"u1"},"input":"x"}`, nil, "pck"},
		{"metadata.user_id", "/v1/messages", `{"model":"sonnet-cheap","metadata":{"user_id":"u1"},"messages":[{"role":"user","content":"a"}]}`, nil, "u1"},
		{"messages 指纹", "/v1/messages",
			`{"model":"sonnet-cheap","system": [{"type":"text","text":"S"}] ,"messages":[ {"role":"user","content":"first"} , {"role":"assistant","content":"second"}]}`,
			nil, fingerprint(`[{"type":"text","text":"S"}]`, `{"role":"user","content":"first"}`)},
		{"messages 没有 system 时的指纹", "/v1/messages", `{"model":"sonnet-cheap","messages":[{"role":"user","content":"only"}]}`,
			nil, fingerprint("", `{"role":"user","content":"only"}`)},
		{"responses 指纹取 input 首项", "/v1/responses",
			`{"model":"sonnet-cheap","instructions":"be terse","input":[{"role":"user","content":"q1"},{"role":"user","content":"q2"}]}`,
			nil, fingerprint(`"be terse"`, `{"role":"user","content":"q1"}`)},
		{"responses 的 input 是字符串", "/v1/responses", `{"model":"sonnet-cheap","input":"plain question"}`,
			nil, fingerprint("", `"plain question"`)},
		{"超长的 session_id 换成摘要", "/v1/messages", `{"model":"sonnet-cheap","session_id":"` + long + `","messages":[]}`,
			nil, hex.EncodeToString(longSum[:])},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.upstream.on("p1", respond(http.StatusOK, `{"id":"ok"}`))

			rec := h.post(tc.path, tc.body, tc.headers...)

			expectStatus(t, rec, http.StatusOK)
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(h.upstream.captured()[0].body, &fields); err != nil {
				t.Fatalf("上游请求体：%v", err)
			}
			if got := jsonString(fields["session_id"]); got != tc.want {
				t.Errorf("上游 session_id = %q，期望 %q", got, tc.want)
			}
			if log := h.lastLog(); log.SessionID != tc.want {
				t.Errorf("审计日志 SessionID = %q，期望 %q", log.SessionID, tc.want)
			}
		})
	}

	t.Run("没有任何来源时不写 session_id", func(t *testing.T) {
		h := newHarness(t)
		h.upstream.on("p1", respond(http.StatusOK, `{"id":"ok"}`))
		h.post("/v1/messages", `{"model":"sonnet-cheap","messages":[]}`)
		if body := string(h.upstream.captured()[0].body); strings.Contains(body, "session_id") {
			t.Errorf("上游请求体不应带 session_id：%s", body)
		}
	})
}

func TestRequestFeaturesFilterCandidates(t *testing.T) {
	noTools := func(ep *openrouter.Endpoint) { ep.SupportedParameters = []string{"max_tokens"} }
	smallOutput := func(ep *openrouter.Endpoint) { ep.MaxCompletionTokens = ptr(1000) }
	cases := []struct {
		name     string
		p1       func(*openrouter.Endpoint)
		path     string
		body     string
		provider string
	}{
		{"没有 tools 时走最便宜的端点", noTools, "/v1/messages", `{"model":"sonnet-cheap","messages":[]}`, "p1"},
		{"tools 为空数组不算带工具", noTools, "/v1/messages", `{"model":"sonnet-cheap","tools":[ ],"messages":[]}`, "p1"},
		{"带 tools 跳过不支持的端点", noTools, "/v1/messages", `{"model":"sonnet-cheap","tools":[{"name":"t"}],"messages":[]}`, "p2"},
		{"messages 的 output_config.format 为 json_schema", noTools, "/v1/messages",
			`{"model":"sonnet-cheap","output_config":{"format":{"type":"json_schema","schema":{}}},"messages":[]}`, "p2"},
		{"messages 的 output_config.format 为 text", noTools, "/v1/messages",
			`{"model":"sonnet-cheap","output_config":{"format":{"type":"text"}},"messages":[]}`, "p1"},
		{"messages 不看 text.format", noTools, "/v1/messages",
			`{"model":"sonnet-cheap","text":{"format":{"type":"json_schema"}},"messages":[]}`, "p1"},
		{"responses 的 text.format 为 json_schema", noTools, "/v1/responses",
			`{"model":"sonnet-cheap","text":{"format":{"type":"json_schema"}},"input":"x"}`, "p2"},
		{"responses 的 text.format 为 text", noTools, "/v1/responses",
			`{"model":"sonnet-cheap","text":{"format":{"type":"text"}},"input":"x"}`, "p1"},
		{"max_tokens 为 null 时不按输出上限过滤", smallOutput, "/v1/messages", `{"model":"sonnet-cheap","max_tokens": null ,"messages":[]}`, "p1"},
		{"max_tokens 在上限内", smallOutput, "/v1/messages", `{"model":"sonnet-cheap","max_tokens":1000,"messages":[]}`, "p1"},
		{"max_tokens 超过端点上限", smallOutput, "/v1/messages", `{"model":"sonnet-cheap","max_tokens":1001,"messages":[]}`, "p2"},
		{"responses 取 max_output_tokens", smallOutput, "/v1/responses", `{"model":"sonnet-cheap","max_output_tokens":1001,"input":"x"}`, "p2"},
		{"responses 不看 max_tokens", smallOutput, "/v1/responses", `{"model":"sonnet-cheap","max_tokens":1001,"input":"x"}`, "p1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(s *setup) {
				s.endpoints = []openrouter.Endpoint{endpoint("p1", "fp8", 10, 10, tc.p1), endpoint("p2", "fp16", 20, 20)}
			})
			ok := respond(http.StatusOK, `{"id":"ok"}`)
			h.upstream.on("p1", ok)
			h.upstream.on("p2", ok)

			rec := h.post(tc.path, tc.body)

			expectStatus(t, rec, http.StatusOK)
			expectHeader(t, rec, headerProvider, tc.provider)
			expectHeader(t, rec, headerHop, "0")
		})
	}
}

func TestInlineBase64ImageDoesNotInflatePromptEstimate(t *testing.T) {
	image := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("\x89PNG\x00\xff\x10binary", 40000)))
	if len(image) < 600_000 {
		t.Fatalf("测试图片只有 %d 字节", len(image))
	}
	withImage := `{"model":"sonnet-cheap","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` +
		image + `"}},{"type":"text","text":"what is this?"}]}]}`
	prose := `{"model":"sonnet-cheap","messages":[{"role":"user","content":"` + strings.Repeat("lorem ipsum dolor ", len(image)/18) + `"}]}`

	h := newHarness(t)
	h.upstream.on("p1", respond(http.StatusOK, `{"id":"ok"}`))

	rec := h.post("/v1/messages", withImage)
	expectStatus(t, rec, http.StatusOK)
	expectHeader(t, rec, headerProvider, "p1")

	rec = h.post("/v1/messages", prose)
	expectStatus(t, rec, http.StatusServiceUnavailable)
	expectHeader(t, rec, headerFailReason, "empty_pool")
	if got := h.upstream.tags(); len(got) != 1 {
		t.Errorf("上游请求 = %v，期望只有带图片的那一次", got)
	}
}

func TestEffectiveBodyLenCapsOnlyLongBase64Runs(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"短文本原样计数", `{"a":"hello world"}`, 19},
		{"刚好到阈值不封顶", `"` + strings.Repeat("A", base64RunThreshold) + `"`, base64RunThreshold + 2},
		{"超过阈值按 4800 计", `"` + strings.Repeat("A", base64RunThreshold+1) + `"`, base64RunCap + 2},
		{"两段各自封顶", `"` + strings.Repeat("Zz09+/=", 5000) + `","` + strings.Repeat("-_", 20000) + `"`, 2*base64RunCap + 5},
		{"空白打断的长文本不封顶", strings.Repeat("abcdefgh ", 4000), 36000},
	}
	for _, tc := range cases {
		if got := effectiveBodyLen([]byte(tc.body)); got != tc.want {
			t.Errorf("%s：effectiveBodyLen = %d，期望 %d", tc.name, got, tc.want)
		}
	}
}
