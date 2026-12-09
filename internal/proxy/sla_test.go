package proxy

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hewenyu/xiaoai/internal/router"
)

func withMinThroughput(tps float64) func(*setup) {
	return func(s *setup) { s.group.Filters.MinThroughputP90TPS = tps }
}

func (h *harness) generateOver(generation time.Duration, head, tail []string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sse(head...)(w, r)
		h.clock.await(h.t, idleReadTimeout, 1)
		h.clock.advance(generation)
		sse(tail...)(w, r)
	}
}

func messagesWithUsage(outputTokens int) (head, tail []string) {
	frames := messageStream("p1")
	usage := "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":" +
		strconv.Itoa(outputTokens) + "}}\n\n"
	return frames[:2], []string{frames[2], frames[3], usage, frames[5]}
}

type stallingWriter struct {
	*httptest.ResponseRecorder
	clock *fakeClock
	stall time.Duration
}

func (w *stallingWriter) Write(b []byte) (int, error) {
	w.clock.advance(w.stall)
	return w.ResponseRecorder.Write(b)
}

func TestSlowUpstreamIsCooledDownAfterTheStream(t *testing.T) {
	cases := []struct {
		name       string
		tokens     int
		generation time.Duration
		minTPS     float64
		cooled     bool
	}{
		{"10 tps 低于阈值的一半", 100, 10 * time.Second, 100, true},
		{"正好一半不淘汰", 100, 2 * time.Second, 100, false},
		{"略低于一半", 99, 2 * time.Second, 100, true},
		{"输出不足 64 Token 不评估", 63, 60 * time.Second, 100, false},
		{"64 Token 开始评估", 64, 60 * time.Second, 100, true},
		{"净生成不足 500ms 不评估", 64, 499 * time.Millisecond, 1000, false},
		{"净生成 500ms 开始评估", 64, 500 * time.Millisecond, 1000, true},
		{"路由组没有吞吐阈值", 100, 60 * time.Second, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, withMinThroughput(tc.minTPS))
			head, tail := messagesWithUsage(tc.tokens)
			h.upstream.on("p1", h.generateOver(tc.generation, head, tail))

			rec := h.post("/v1/messages", messagesBody)

			expectStatus(t, rec, http.StatusOK)
			want := map[router.EndpointKey]string{}
			if tc.cooled {
				want[key("p1", "fp8")] = reasonLowThroughput
			}
			h.expectCooldowns(want)
			if log := h.lastLog(); log.Outcome != outcomeSuccess || log.CompletionTokens != tc.tokens {
				t.Errorf("审计日志 = %+v", log)
			}
		})
	}
}

func TestSlowDownstreamClientDoesNotCountAgainstTheEndpoint(t *testing.T) {
	h := newHarness(t, withMinThroughput(100))
	head, tail := messagesWithUsage(100)
	h.upstream.on("p1", h.generateOver(time.Second, head, tail))
	slow := &stallingWriter{ResponseRecorder: httptest.NewRecorder(), clock: h.clock, stall: 30 * time.Second}

	h.handler.ServeHTTP(slow, h.request("/v1/messages", messagesBody))

	expectStatus(t, slow.ResponseRecorder, http.StatusOK)
	h.expectCooldowns(nil)
	if elapsed := h.lastLog().DurationMs; elapsed < 60_000 {
		t.Fatalf("下游写阻塞只占了 %d ms，这个用例没有制造出反压", elapsed)
	}
}

func TestThroughputFallsBackToDataBytesWithoutUsage(t *testing.T) {
	frames := responseStream("p1")
	pad := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"0123456789012345678901234567890123456789\"}\n\n"
	completed := "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"error\":null}}\n\n"
	head := []string{frames[0], frames[2]}
	tail := []string{pad, pad, pad, pad, completed, frames[5]}
	tokens := dataPayloadBytes(append(append([]string{}, head...), tail...)...) / 4
	if tokens < 64 {
		t.Fatalf("估算的 Token 数只有 %d，不足以触发评估", tokens)
	}

	for _, tc := range []struct {
		name       string
		generation time.Duration
		cooled     bool
	}{
		{"估算吞吐高于阈值", time.Duration(float64(tokens)/50*float64(time.Second)) - time.Second, false},
		{"估算吞吐低于阈值", time.Duration(float64(tokens)/50*float64(time.Second)) + time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, withMinThroughput(100))
			h.upstream.on("p1", h.generateOver(tc.generation, head, tail))

			rec := h.post("/v1/responses", responsesBody)

			expectStatus(t, rec, http.StatusOK)
			want := map[router.EndpointKey]string{}
			if tc.cooled {
				want[key("p1", "fp8")] = reasonLowThroughput
			}
			h.expectCooldowns(want)
		})
	}
}

func TestMessageStartPlaceholderDoesNotMaskThroughputFallback(t *testing.T) {
	frames := messageStream("p1")
	text := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"" +
		strings.Repeat("lorem ipsum ", 40) + "\"}}\n\n"
	deltaWithoutUsage := "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n"
	for _, placeholder := range []int{0, 1} {
		start := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_p1\",\"usage\":{\"input_tokens\":12,\"output_tokens\":" +
			strconv.Itoa(placeholder) + "}}}\n\n"
		head := []string{start, frames[1]}
		tail := []string{text, frames[3], deltaWithoutUsage, frames[5]}
		tokens := dataPayloadBytes(append(append([]string{}, head...), tail...)...) / estimatedBytesPerOutputToken
		if tokens < slaMinOutputTokens {
			t.Fatalf("估算的 Token 数只有 %d，不足以触发评估", tokens)
		}
		atThreshold := time.Duration(float64(tokens) / 50 * float64(time.Second))
		for _, tc := range []struct {
			name       string
			generation time.Duration
			cooled     bool
		}{
			{"估算吞吐高于阈值", atThreshold - time.Second, false},
			{"估算吞吐低于阈值", atThreshold + time.Second, true},
		} {
			t.Run(tc.name+"/占位 output_tokens="+strconv.Itoa(placeholder), func(t *testing.T) {
				h := newHarness(t, withMinThroughput(100))
				h.upstream.on("p1", h.generateOver(tc.generation, head, tail))

				rec := h.post("/v1/messages", messagesBody)

				expectStatus(t, rec, http.StatusOK)
				want := map[router.EndpointKey]string{}
				if tc.cooled {
					want[key("p1", "fp8")] = reasonLowThroughput
				}
				h.expectCooldowns(want)
				if log := h.lastLog(); log.Outcome != outcomeSuccess || log.PromptTokens != 12 || log.CompletionTokens != 0 {
					t.Errorf("审计日志 = %+v，期望 success、PromptTokens 12、CompletionTokens 0", log)
				}
			})
		}
	}
}

func TestInterruptedStreamIsNotJudgedForThroughput(t *testing.T) {
	h := newHarness(t, withMinThroughput(100))
	head, tail := messagesWithUsage(100)
	h.upstream.on("p1", h.generateOver(60*time.Second, head, tail[:3]))

	rec := h.post("/v1/messages", messagesBody)

	expectStatus(t, rec, http.StatusOK)
	h.expectCooldowns(nil)
	if log := h.lastLog(); log.Outcome != outcomeStreamInterrupted {
		t.Errorf("审计日志 Outcome = %q，期望 %q", log.Outcome, outcomeStreamInterrupted)
	}
}
