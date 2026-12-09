package proxy

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hewenyu/xiaoai/internal/router"
)

func TestMessagesHandshakeThenStallFailsOverInvisibly(t *testing.T) {
	h := newHarness(t)
	handshake := []string{": OPENROUTER PROCESSING\n\n", messageStream("p1")[0]}
	h.upstream.on("p1", h.upstream.sseThenHang(nil, handshake...))
	h.upstream.on("p2", sse(messageStream("p2")...))
	h.fireTTFTOnceConsumed(0, handshake...)

	rec := h.post("/v1/messages", messagesBody)

	expectStatus(t, rec, http.StatusOK)
	if got, want := rec.Body.String(), strings.Join(messageStream("p2"), ""); got != want {
		t.Errorf("下游收到的流 =\n%s\n期望只有顺位 2 的流：\n%s", got, want)
	}
	expectHeader(t, rec, headerHop, "1")
	expectHeader(t, rec, headerGroup, groupAlias)
	expectHeader(t, rec, headerModel, modelID)
	expectHeader(t, rec, headerProvider, "p2")
	expectHeader(t, rec, headerQuantization, "fp16")
	expectHeader(t, rec, headerDiscount, "0.20")
	expectHeader(t, rec, headerPriceIn, "20.00")
	expectHeader(t, rec, headerPriceOut, "20.00")
	expectHeader(t, rec, headerContentType, "text/event-stream")
	h.expectCooldowns(map[router.EndpointKey]string{key("p1", "fp8"): reasonTTFTTimeout})
	h.expectCooldownRemaining(key("p1", "fp8"), defaultSetup().group.CooldownSec)

	log := h.lastLog()
	if log.Outcome != outcomeSuccess || log.Hop != 1 || log.Attempts != 2 || log.ProviderTag != "p2" ||
		log.PromptTokens != 12 || log.CompletionTokens != 7 || !log.Stream || log.Protocol != "messages" {
		t.Errorf("审计日志 = %+v", log)
	}
}

func TestResponsesWithoutEventLinesStallFailsOver(t *testing.T) {
	h := newHarness(t)
	handshake := responseStream("p1")[:2]
	h.upstream.on("p1", h.upstream.sseThenHang(nil, handshake...))
	h.upstream.on("p2", sse(responseStream("p2")...))
	h.fireTTFTOnceConsumed(0, handshake...)

	rec := h.post("/v1/responses", responsesBody)

	expectStatus(t, rec, http.StatusOK)
	want := strings.Join(responseStream("p2"), "")
	if got := rec.Body.String(); got != want {
		t.Errorf("下游收到的流 =\n%s\n期望：\n%s", got, want)
	}
	if !strings.HasPrefix(rec.Body.String(), responseStream("p2")[0]) {
		t.Error("顺位 2 的 response.created 帧没有原样保留在流的开头")
	}
	expectHeader(t, rec, headerHop, "1")
	h.expectCooldowns(map[router.EndpointKey]string{key("p1", "fp8"): reasonTTFTTimeout})
	if got := h.upstream.captured()[0].path; got != "/api/v1/responses" {
		t.Errorf("上游路径 = %q，期望 /api/v1/responses", got)
	}
	if log := h.lastLog(); log.CompletionTokens != 5 || log.PromptTokens != 9 {
		t.Errorf("从 response.completed 取到的 usage = %d/%d，期望 9/5", log.PromptTokens, log.CompletionTokens)
	}
}

func TestHandshakeFramesNeverCountAsFirstPacket(t *testing.T) {
	msg, resp := messageStream("p1"), responseStream("p1")
	queued := "data: {\"type\":\"response.queued\",\"response\":{\"status\":\"queued\"}}\n\n"
	cases := []struct {
		name       string
		path, body string
		handshake  []string
	}{
		{"message_start", "/v1/messages", messagesBody, []string{msg[0]}},
		{"message_start 加 message_delta", "/v1/messages", messagesBody, []string{msg[0], msg[4]}},
		{"带 event 行的 response.created", "/v1/responses", responsesBody,
			[]string{"event: response.created\n" + resp[0]}},
		{"response.created", "/v1/responses", responsesBody, []string{resp[0]}},
		{"response.in_progress", "/v1/responses", responsesBody, []string{resp[1]}},
		{"response.queued", "/v1/responses", responsesBody, []string{queued}},
		{"只有 id 和 retry 的帧", "/v1/responses", responsesBody, []string{"id: 1\nretry: 3000\n\n"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			want := messageStream("p2")
			if tc.path == "/v1/responses" {
				want = responseStream("p2")
			}
			h.upstream.on("p1", h.upstream.sseThenHang(nil, tc.handshake...))
			h.upstream.on("p2", sse(want...))
			h.fireTTFTOnceConsumed(0, tc.handshake...)

			rec := h.post(tc.path, tc.body)

			expectStatus(t, rec, http.StatusOK)
			if got := rec.Body.String(); got != strings.Join(want, "") {
				t.Errorf("下游收到的流 =\n%s\n期望只有顺位 2 的流", got)
			}
			expectHeader(t, rec, headerHop, "1")
			h.expectCooldowns(map[router.EndpointKey]string{key("p1", "fp8"): reasonTTFTTimeout})
		})
	}
}

func TestPreCommitStreamFailuresCoolDownAndFailOver(t *testing.T) {
	created := responseStream("p1")[0]
	start := messageStream("p1")[0]
	cases := []struct {
		name       string
		path, body string
		frames     []string
		reason     string
	}{
		{"responses 的 response.failed", "/v1/responses", responsesBody,
			[]string{created, "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"server_error\"}}}\n\n"}, reasonStreamError},
		{"responses 的 response.status 为 failed", "/v1/responses", responsesBody,
			[]string{created, "data: {\"type\":\"response.done\",\"response\":{\"status\":\"failed\"}}\n\n"}, reasonStreamError},
		{"responses 的 response.error 非空", "/v1/responses", responsesBody,
			[]string{created, "data: {\"type\":\"response.done\",\"response\":{\"status\":\"x\",\"error\":{\"message\":\"boom\"}}}\n\n"}, reasonStreamError},
		{"responses 握手后只有 [DONE]", "/v1/responses", responsesBody, []string{created, "data: [DONE]\n\n"}, reasonStreamError},
		{"messages 的 event: error", "/v1/messages", messagesBody,
			[]string{start, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"x\"}}\n\n"}, reasonStreamError},
		{"data 里 type 为 error 而没有 event 行", "/v1/messages", messagesBody,
			[]string{start, "data: {\"type\":\"error\",\"error\":{\"message\":\"x\"}}\n\n"}, reasonStreamError},
		{"data 顶层 error 非空", "/v1/messages", messagesBody,
			[]string{"data: {\"error\":{\"message\":\"provider exploded\",\"code\":502}}\n\n"}, reasonStreamError},
		{"握手后意外 EOF", "/v1/messages", messagesBody, []string{": OPENROUTER PROCESSING\n\n", start}, reasonUnexpectedEOF},
		{"半个帧后 EOF", "/v1/messages", messagesBody, []string{start, "event: content_block_start\ndata: {\"type\":\"content_bl"}, reasonUnexpectedEOF},
		{"没有 message_start 的 message_stop", "/v1/messages", messagesBody,
			[]string{"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"}, reasonStreamError},
		{"握手帧超过预读上限", "/v1/messages", messagesBody,
			[]string{"event: message_start\ndata: {\"type\":\"message_start\",\"pad\":\"" + strings.Repeat("x", maxPrereadBytes) + "\"}\n\n"}, reasonPrereadOverflow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.upstream.on("p1", sse(tc.frames...))
			want := messageStream("p2")
			if tc.path == "/v1/responses" {
				want = responseStream("p2")
			}
			h.upstream.on("p2", sse(want...))

			rec := h.post(tc.path, tc.body)

			expectStatus(t, rec, http.StatusOK)
			if got := rec.Body.String(); got != strings.Join(want, "") {
				t.Errorf("下游收到的流 =\n%s\n期望只有顺位 2 的流", got)
			}
			expectHeader(t, rec, headerHop, "1")
			h.expectCooldowns(map[router.EndpointKey]string{key("p1", "fp8"): tc.reason})
		})
	}
}

func TestPingAndCommentFramesAreDroppedWhole(t *testing.T) {
	h := newHarness(t)
	frames := messageStream("p1")
	h.upstream.on("p1", sse(
		": OPENROUTER PROCESSING\n\n",
		frames[0],
		"event: ping\ndata: {\"type\": \"ping\"}\n\n",
		": OPENROUTER PROCESSING\r\n\r\n",
		frames[1],
		"event: ping\ndata: {\"type\": \"ping\"}\n\n",
		frames[2], frames[3],
		"data: {\"type\":\"ping\"}\n\n",
		frames[4], frames[5],
	))

	rec := h.post("/v1/messages", messagesBody)

	expectStatus(t, rec, http.StatusOK)
	if got, want := rec.Body.String(), strings.Join(frames, ""); got != want {
		t.Errorf("下游收到的流 =\n%q\n期望去掉 ping 和注释帧后的：\n%q", got, want)
	}
	if strings.Contains(rec.Body.String(), "ping") || strings.Contains(rec.Body.String(), "OPENROUTER") {
		t.Error("下游的流里残留了 ping 或注释帧的内容")
	}
	expectHeader(t, rec, headerHop, "0")
	h.expectCooldowns(nil)
}

func TestZeroBlockMessageIsCommittedWithoutCooldown(t *testing.T) {
	h := newHarness(t)
	frames := messageStream("p1")
	zeroBlock := []string{frames[0], frames[4], frames[5]}
	h.upstream.on("p1", sse(zeroBlock...))

	rec := h.post("/v1/messages", messagesBody)

	expectStatus(t, rec, http.StatusOK)
	if got, want := rec.Body.String(), strings.Join(zeroBlock, ""); got != want {
		t.Errorf("下游收到的流 =\n%s\n期望：\n%s", got, want)
	}
	expectHeader(t, rec, headerHop, "0")
	expectHeader(t, rec, headerProvider, "p1")
	h.expectCooldowns(nil)
	if got := h.upstream.tags(); len(got) != 1 {
		t.Errorf("上游请求 = %v，期望只请求 p1 一次", got)
	}
}

func TestCRLFFramesAndUnknownEventsCommit(t *testing.T) {
	h := newHarness(t)
	frames := []string{
		"event: response.created\r\ndata: {\"type\":\"response.created\",\"response\":{\"status\":\"in_progress\"}}\r\n\r\n",
		"id: 7\r\nretry: 100\r\n\r\n",
		"event: response.brand_new_event\r\ndata: {\"type\":\"response.brand_new_event\"}\r\n\r\n",
		"event: response.completed\r\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\r\n\r\n",
	}
	h.upstream.on("p1", sse(frames...))

	rec := h.post("/v1/responses", responsesBody)

	expectStatus(t, rec, http.StatusOK)
	if got, want := rec.Body.String(), strings.Join(frames, ""); got != want {
		t.Errorf("下游收到的流 = %q，期望 %q", got, want)
	}
	expectHeader(t, rec, headerHop, "0")
	h.expectCooldowns(nil)
}

func TestFirstPacketRacingWithFiredTimerIsNotCommitted(t *testing.T) {
	cases := []struct {
		name     string
		override func(first func() *fakeTimer) func(*fakeTimer) (bool, bool)
	}{
		{"Stop 返回 false：定时器已触发而取消还没执行", func(first func() *fakeTimer) func(*fakeTimer) (bool, bool) {
			return func(timer *fakeTimer) (bool, bool) { return timer == first(), false }
		}},
		{"Stop 返回 true 而 attemptCtx 已取消", func(first func() *fakeTimer) func(*fakeTimer) (bool, bool) {
			return func(timer *fakeTimer) (bool, bool) {
				if timer != first() {
					return false, false
				}
				timer.f()
				return true, true
			}
		}},
	}
	for _, tc := range cases {
		for _, path := range []string{"/v1/messages", "/v1/responses"} {
			t.Run(tc.name+path, func(t *testing.T) {
				h := newHarness(t)
				body, p1, p2 := messagesBody, messageStream("p1"), messageStream("p2")
				if path == "/v1/responses" {
					body, p1, p2 = responsesBody, responseStream("p1"), responseStream("p2")
				}
				h.upstream.on("p1", h.upstream.sseThenHang(nil, p1...))
				h.upstream.on("p2", sse(p2...))
				h.clock.mu.Lock()
				h.clock.stopOverride = tc.override(func() *fakeTimer {
					for _, timer := range h.clock.timers {
						if timer.d == testTTFT {
							return timer
						}
					}
					return nil
				})
				h.clock.mu.Unlock()

				rec := h.post(path, body)

				expectStatus(t, rec, http.StatusOK)
				if got := rec.Body.String(); got != strings.Join(p2, "") {
					t.Errorf("下游收到的流 =\n%s\n期望只有顺位 2 的流", got)
				}
				expectHeader(t, rec, headerHop, "1")
				h.expectCooldowns(map[router.EndpointKey]string{key("p1", "fp8"): reasonTTFTTimeout})
			})
		}
	}
}

func TestClientDisconnectBeforeFirstPacketDoesNotCoolDown(t *testing.T) {
	h := newHarness(t)
	sent := make(chan struct{})
	h.upstream.on("p1", h.upstream.sseThenHang(sent, messageStream("p1")[0]))
	req := h.request("/v1/messages", messagesBody)
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	go func() {
		<-sent
		cancel()
	}()

	rec := h.serve(req.WithContext(ctx))

	if rec.Body.Len() != 0 {
		t.Errorf("下游断开后仍写出了响应体：%s", rec.Body.String())
	}
	h.expectCooldowns(nil)
	if got := h.upstream.tags(); len(got) != 1 || got[0] != "p1" {
		t.Errorf("上游请求 = %v，期望只请求 p1 一次", got)
	}
	if log := h.lastLog(); log.Outcome != outcomeClientDisconnected {
		t.Errorf("审计日志 Outcome = %q，期望 %q", log.Outcome, outcomeClientDisconnected)
	}
}

func TestIdleReadWatchdogCancelsHungStream(t *testing.T) {
	h := newHarness(t)
	frames := messageStream("p1")
	h.upstream.on("p1", h.upstream.sseThenHang(nil, frames[:3]...))
	go func() { h.clock.await(t, idleReadTimeout, 2).fire() }()

	rec := h.post("/v1/messages", messagesBody)

	expectStatus(t, rec, http.StatusOK)
	if got, want := rec.Body.String(), strings.Join(frames[:3], ""); got != want {
		t.Errorf("下游收到的流 = %q，期望 %q", got, want)
	}
	if log := h.lastLog(); log.Outcome != outcomeIdleTimeout {
		t.Errorf("审计日志 Outcome = %q，期望 %q", log.Outcome, outcomeIdleTimeout)
	}
	h.expectCooldowns(nil)
}

func TestStreamCutAfterCommitIsRecordedWithoutCooldown(t *testing.T) {
	h := newHarness(t)
	frames := messageStream("p1")
	h.upstream.on("p1", sse(frames[:3]...))

	rec := h.post("/v1/messages", messagesBody)

	expectStatus(t, rec, http.StatusOK)
	if got, want := rec.Body.String(), strings.Join(frames[:3], ""); got != want {
		t.Errorf("下游收到的流 = %q，期望 %q", got, want)
	}
	if log := h.lastLog(); log.Outcome != outcomeStreamInterrupted {
		t.Errorf("审计日志 Outcome = %q，期望 %q", log.Outcome, outcomeStreamInterrupted)
	}
	h.expectCooldowns(nil)
}

func TestOversizedFrameAfterCommitIsRelayedIntact(t *testing.T) {
	h := newHarness(t)
	frames := messageStream("p1")
	huge := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"" +
		strings.Repeat("y", maxRelayFrameBytes+maxRelayFrameBytes/2) + "\"}}\n\n"
	stream := []string{frames[0], frames[1], huge, frames[3], frames[4], frames[5]}
	h.upstream.on("p1", sse(stream...))

	rec := h.post("/v1/messages", messagesBody)

	expectStatus(t, rec, http.StatusOK)
	if got, want := rec.Body.String(), strings.Join(stream, ""); got != want {
		t.Errorf("超大帧没有逐字节透传：长度 %d，期望 %d", len(got), len(want))
	}
	if log := h.lastLog(); log.Outcome != outcomeSuccess || log.CompletionTokens != 7 {
		t.Errorf("审计日志 = %+v，期望 success 且 CompletionTokens 为 7", log)
	}
}

func TestOversizedTerminalFrameStillCompletesTheStream(t *testing.T) {
	frames := responseStream("p1")
	completedWith := func(padBytes int) string {
		return "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"error\":null,\"output_text\":\"" +
			strings.Repeat("z", padBytes) + "\",\"usage\":{\"input_tokens\":9,\"output_tokens\":5}}}\n\n"
	}
	for _, tc := range []struct {
		name             string
		padBytes         int
		outcome          string
		prompt, complete int
	}{
		{"4 MiB 到 32 MiB 之间照常识别终止事件和 usage", maxRelayFrameBytes + maxRelayFrameBytes/2, outcomeSuccess, 9, 5},
		{"超过 32 MiB 放弃识别", maxUpstreamBodyBytes, outcomeStreamInterrupted, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			stream := []string{frames[0], frames[1], frames[2], frames[3], completedWith(tc.padBytes), frames[5]}
			h.upstream.on("p1", sse(stream...))

			rec := h.post("/v1/responses", responsesBody)

			expectStatus(t, rec, http.StatusOK)
			if got, want := rec.Body.String(), strings.Join(stream, ""); got != want {
				t.Errorf("超大终止帧没有逐字节透传：长度 %d，期望 %d", len(got), len(want))
			}
			h.expectCooldowns(nil)
			if log := h.lastLog(); log.Outcome != tc.outcome || log.PromptTokens != tc.prompt || log.CompletionTokens != tc.complete {
				t.Errorf("审计日志 = %+v，期望 %s、Token %d/%d", log, tc.outcome, tc.prompt, tc.complete)
			}
		})
	}
}

func TestUnterminatedOrMalformedTerminalFrameDoesNotCompleteTheStream(t *testing.T) {
	frames := responseStream("p1")
	pad := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"0123456789012345678901234567890123456789\"}\n\n"
	head := []string{frames[0], frames[2]}
	body := []string{pad, pad, pad, pad}
	if tokens := dataPayloadBytes(append(append([]string{}, head...), body...)...) / estimatedBytesPerOutputToken; tokens < slaMinOutputTokens {
		t.Fatalf("估算的 Token 数只有 %d，旧实现也不会因此冷却，用例失去意义", tokens)
	}
	const truncated = "{\"type\":\"response.completed\",\"response\":{\"status\":\"compl"
	for _, tc := range []struct{ name, tail string }{
		{"带 event 行的半截 data 后 EOF", "event: response.completed\ndata: " + truncated},
		{"JSON 完整但没有空行就 EOF", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"error\":null}}\n"},
		{"以空行结束而 data 不是合法 JSON", "event: response.completed\ndata: " + truncated + "\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, withMinThroughput(100))
			tail := append(append([]string{}, body...), tc.tail)
			h.upstream.on("p1", h.generateOver(time.Minute, head, tail))

			rec := h.post("/v1/responses", responsesBody)

			expectStatus(t, rec, http.StatusOK)
			if got, want := rec.Body.String(), strings.Join(head, "")+strings.Join(tail, ""); got != want {
				t.Errorf("下游收到的流 = %q，期望 %q", got, want)
			}
			h.expectCooldowns(nil)
			if log := h.lastLog(); log.Outcome != outcomeStreamInterrupted {
				t.Errorf("审计日志 Outcome = %q，期望 %q", log.Outcome, outcomeStreamInterrupted)
			}
		})
	}
}

func TestStickySessionPinsCommittedEndpoint(t *testing.T) {
	h := newHarness(t)
	h.upstream.on("p1", respond(http.StatusInternalServerError, `{"error":{"message":"boom"}}`), sse(messageStream("p1")...))
	h.upstream.on("p2", sse(messageStream("p2")...))

	first := h.post("/v1/messages", messagesBody, "X-Session-ID", "conversation-1")
	expectHeader(t, first, headerProvider, "p2")
	if !h.router.ClearCooldown(key("p1", "fp8")) {
		t.Fatal("p1 应当因为 500 在冷却池里")
	}

	sticky := h.post("/v1/messages", messagesBody, "X-Session-ID", "conversation-1")
	expectHeader(t, sticky, headerProvider, "p2")
	expectHeader(t, sticky, headerHop, "0")

	other := h.post("/v1/messages", messagesBody, "X-Session-ID", "conversation-2")
	expectHeader(t, other, headerProvider, "p1")
	expectHeader(t, other, headerHop, "0")
}
