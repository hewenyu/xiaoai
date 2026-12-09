package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/hewenyu/xiaoai/internal/router"
)

const (
	headerGroup        = "X-Arbiter-Group"
	headerModel        = "X-Arbiter-Model"
	headerProvider     = "X-Arbiter-Provider"
	headerQuantization = "X-Arbiter-Quantization"
	headerDiscount     = "X-Arbiter-Discount"
	headerHop          = "X-Arbiter-Hop"
	headerPriceIn      = "X-Arbiter-Price-In"
	headerPriceOut     = "X-Arbiter-Price-Out"
	headerAttempted    = "X-Arbiter-Attempted"
	headerFailReason   = "X-Arbiter-Fail-Reason"
	headerRequestID    = "X-Arbiter-Request-Id"
	headerCacheControl = "Cache-Control"

	failEmptyPool           = "empty_pool"
	failAllCandidatesFailed = "all_candidates_failed"
	failUpstreamAccount     = "upstream_account_error"
	failClientError         = "client_error"
	failUnknownModel        = "unknown_model"

	outcomeSuccess            = "success"
	outcomeClientDisconnected = "client_disconnected"
	outcomeStreamInterrupted  = "stream_interrupted"
	outcomeIdleTimeout        = "idle_timeout"

	reasonTTFTTimeout     = "ttft_timeout"
	reasonUpstreamIO      = "upstream_io_error"
	reasonStatusPrefix    = "upstream_status_"
	reasonStreamError     = "stream_error_frame"
	reasonUnexpectedEOF   = "stream_unexpected_eof"
	reasonPrereadOverflow = "preread_overflow"
	reasonInvalidBody     = "invalid_upstream_body"
	reasonErrorBody       = "upstream_error_body"
	reasonLowThroughput   = "low_throughput_sla"

	discountMinDecimals = 2
	discountMaxDecimals = 4
	priceMaxDecimals    = 6
)

type verdict int

const (
	tryNext verdict = iota
	finished
)

type exchange struct {
	proxy     *Proxy
	wire      wire
	w         http.ResponseWriter
	r         *http.Request
	in        *inboundRequest
	requestID string
	startedAt time.Time

	sel         router.Selection
	apiKey      string
	attempts    int
	lastFailure string
	lastEntry   router.AuditEntry
}

func (x *exchange) run() {
	x.w.Header().Set(headerRequestID, x.requestID)
	sel, err := x.proxy.router.SelectCandidates(x.in.route)
	x.apiKey = x.proxy.router.OpenRouterAPIKey()
	switch {
	case errors.Is(err, router.ErrUnknownModel), errors.Is(err, router.ErrProtocolMismatch):
		x.refuse(errModelNotFound, failUnknownModel, err.Error(), router.AuditEntry{})
		return
	case err != nil:
		x.refuse(errEmptyPool, failEmptyPool, err.Error(), router.AuditEntry{})
		return
	case x.apiKey == "":
		x.refuse(errEmptyPool, failEmptyPool, "未配置 OpenRouter 密钥", router.AuditEntry{})
		return
	}
	x.sel = sel
	for hop, cand := range sel.Candidates {
		if x.attempt(hop, cand) == finished {
			return
		}
	}
	x.refuse(errAllCandidatesFailed, failAllCandidatesFailed, "全部候选端点失败，最后一次: "+x.lastFailure, x.lastEntry)
}

func (x *exchange) refuse(kind errorKind, reason, message string, entry router.AuditEntry) {
	status := kind.shape().status
	x.failHeaders(reason)
	writeJSON(x.w, status, x.wire.errorBody(kind, message))
	entry.Outcome, entry.Error, entry.StatusCode = reason, message, status
	x.record(entry)
}

func (x *exchange) failHeaders(reason string) {
	h := x.w.Header()
	x.groupHeader()
	h.Set(headerAttempted, strconv.Itoa(x.attempts))
	h.Set(headerFailReason, reason)
}

func (x *exchange) groupHeader() {
	model := x.in.route.Model
	if len(model) <= maxHeaderLen && !strings.ContainsFunc(model, unicode.IsControl) {
		x.w.Header().Set(headerGroup, model)
	}
}

func (x *exchange) record(entry router.AuditEntry) {
	now := x.proxy.clock.Now()
	entry.Time = now
	entry.RequestID = x.requestID
	entry.GroupAlias = x.in.route.Model
	entry.Protocol = string(x.wire.protocol)
	entry.SessionID = x.in.route.SessionID
	entry.Stream = x.in.stream
	entry.Attempts = x.attempts
	entry.DurationMs = now.Sub(x.startedAt).Milliseconds()
	x.proxy.router.AppendLog(entry)
}

func (x *exchange) cooldown() time.Duration {
	return time.Duration(x.sel.CooldownSec) * time.Second
}

func (x *exchange) attemptTimeout() time.Duration {
	firstPacket := time.Duration(x.sel.FailoverTTFTMs) * time.Millisecond
	if x.in.stream {
		return firstPacket
	}
	return max(firstPacket, nonStreamTimeout)
}

type attempt struct {
	x      *exchange
	hop    int
	cand   router.Candidate
	ctx    context.Context
	cancel context.CancelFunc
	ttft   router.Timer
}

func (x *exchange) attempt(hop int, cand router.Candidate) verdict {
	x.lastEntry = candidateEntry(hop, cand)
	body, err := x.in.upstreamBody(cand)
	if err != nil {
		x.lastFailure = err.Error()
		return tryNext
	}
	attemptCtx, cancelAttempt := context.WithCancel(x.r.Context())
	defer cancelAttempt()
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, x.proxy.baseURL+x.wire.upstreamPath, bytes.NewReader(body))
	if err != nil {
		x.lastFailure = err.Error()
		return tryNext
	}
	req.Header = upstreamHeader(x.r.Header, x.apiKey)

	a := &attempt{x: x, hop: hop, cand: cand, ctx: attemptCtx, cancel: cancelAttempt}
	a.ttft = x.proxy.clock.AfterFunc(x.attemptTimeout(), cancelAttempt)
	defer a.ttft.Stop()
	x.attempts++
	resp, err := x.proxy.client.Do(req)
	if err != nil {
		return a.providerFailure(reasonUpstreamIO)
	}
	defer func() {
		cancelAttempt()
		_ = resp.Body.Close()
	}()
	switch {
	case resp.StatusCode != http.StatusOK:
		return a.rejectStatus(resp)
	case x.in.stream:
		return a.stream(resp)
	default:
		return a.buffered(resp)
	}
}

func candidateEntry(hop int, cand router.Candidate) router.AuditEntry {
	return router.AuditEntry{
		ModelID:       cand.ModelID,
		ProviderTag:   cand.ProviderTag,
		Quantization:  cand.Quantization,
		Hop:           hop,
		DiscountRatio: cand.WeightedDiscountRatio,
	}
}

func (a *attempt) entry() router.AuditEntry { return candidateEntry(a.hop, a.cand) }

func (a *attempt) providerFailure(reason string) verdict {
	a.ttft.Stop()
	x := a.x
	if x.r.Context().Err() != nil {
		entry := a.entry()
		entry.Outcome = outcomeClientDisconnected
		x.record(entry)
		return finished
	}
	if a.ctx.Err() != nil {
		reason = reasonTTFTTimeout
	}
	x.proxy.router.MarkCooldown(a.cand.Key, x.cooldown(), reason)
	x.lastFailure = reason
	return tryNext
}

func (a *attempt) rejectStatus(resp *http.Response) verdict {
	x, status := a.x, resp.StatusCode
	reason := reasonStatusPrefix + strconv.Itoa(status)
	switch {
	case status == http.StatusUnauthorized || status == http.StatusPaymentRequired:
		a.ttft.Stop()
		x.refuse(errUpstreamAccount, failUpstreamAccount, "OpenRouter 账号被拒绝，上游状态码 "+strconv.Itoa(status), a.entry())
		return finished
	case status == http.StatusNotFound:
		a.ttft.Stop()
		x.lastFailure = reason
		return tryNext
	case status == http.StatusRequestTimeout || status == http.StatusTooManyRequests,
		status < http.StatusBadRequest || status >= http.StatusInternalServerError:
		return a.providerFailure(reason)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	if err != nil {
		return a.providerFailure(reasonUpstreamIO)
	}
	if namesProvider(body) {
		return a.providerFailure(reason)
	}
	a.ttft.Stop()
	if !json.Valid(body) {
		body = x.wire.errorBody(errUpstreamRejected, "上游拒绝了请求，状态码 "+strconv.Itoa(status))
	}
	x.failHeaders(failClientError)
	writeJSON(x.w, status, body)
	entry := a.entry()
	entry.Outcome, entry.Error, entry.StatusCode = failClientError, reason, status
	x.record(entry)
	return finished
}

func namesProvider(body []byte) bool {
	var parsed struct {
		Error struct {
			Metadata struct {
				ProviderName json.RawMessage `json:"provider_name"`
			} `json:"metadata"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &parsed)
	return !absentJSON(parsed.Error.Metadata.ProviderName)
}

func (a *attempt) commit() bool {
	stopped := a.ttft.Stop()
	return a.x.r.Context().Err() == nil && stopped && a.ctx.Err() == nil
}

func (a *attempt) successHeaders(resp *http.Response, fallbackContentType string) {
	h := a.x.w.Header()
	contentType := resp.Header.Get(headerContentType)
	if contentType == "" {
		contentType = fallbackContentType
	}
	h.Set(headerContentType, contentType)
	if cacheControl := resp.Header.Get(headerCacheControl); cacheControl != "" {
		h.Set(headerCacheControl, cacheControl)
	}
	a.x.groupHeader()
	h.Set(headerModel, a.cand.ModelID)
	h.Set(headerProvider, a.cand.ProviderTag)
	h.Set(headerQuantization, a.cand.Quantization)
	h.Set(headerDiscount, formatDecimal(a.cand.WeightedDiscountRatio, discountMinDecimals, discountMaxDecimals))
	h.Set(headerHop, strconv.Itoa(a.hop))
	h.Set(headerPriceIn, formatDecimal(a.cand.RealPrompt1M, discountMinDecimals, priceMaxDecimals))
	h.Set(headerPriceOut, formatDecimal(a.cand.RealCompletion1M, discountMinDecimals, priceMaxDecimals))
}

func formatDecimal(v float64, minDecimals, maxDecimals int) string {
	s := strconv.FormatFloat(v, 'f', maxDecimals, 64)
	end := len(s)
	for end > strings.IndexByte(s, '.')+1+minDecimals && s[end-1] == '0' {
		end--
	}
	return s[:end]
}

func (a *attempt) buffered(resp *http.Response) verdict {
	x := a.x
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBodyBytes+1))
	switch {
	case err != nil:
		return a.providerFailure(reasonUpstreamIO)
	case len(raw) > maxUpstreamBodyBytes:
		return a.providerFailure(reasonInvalidBody)
	}
	body := bytes.TrimSpace(raw)
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return a.providerFailure(reasonInvalidBody)
	}
	if jsonString(fields[fieldType]) == eventError || !absentJSON(fields[fieldError]) || jsonString(fields[fieldStatus]) == statusFailed {
		return a.providerFailure(reasonErrorBody)
	}
	if !a.commit() {
		return a.providerFailure(reasonTTFTTimeout)
	}
	x.proxy.router.BindSession(x.sel.GroupAlias, x.in.route.SessionID, a.cand.Key)
	a.successHeaders(resp, contentTypeJSON)
	x.w.WriteHeader(http.StatusOK)
	ttft := x.proxy.clock.Now().Sub(x.startedAt)
	_, writeErr := x.w.Write(body)

	var stats streamStats
	stats.absorb(fields[fieldUsage])
	entry := a.entry()
	entry.Outcome, entry.StatusCode, entry.TTFTMs = outcomeSuccess, http.StatusOK, ttft.Milliseconds()
	entry.PromptTokens, entry.CompletionTokens = stats.inputTokens, stats.outputTokens
	if writeErr != nil {
		entry.Outcome = outcomeClientDisconnected
	}
	x.record(entry)
	return finished
}

func (a *attempt) stream(resp *http.Response) verdict {
	x := a.x
	frames := newFrameReader(resp.Body)
	var (
		preread         []byte
		stats           streamStats
		sawMessageStart bool
	)
	for firstPacket := false; !firstPacket; {
		frame, complete, err := frames.next(maxPrereadBytes - len(preread))
		switch {
		case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
			return a.providerFailure(reasonUnexpectedEOF)
		case err != nil:
			return a.providerFailure(reasonUpstreamIO)
		case !complete:
			return a.providerFailure(reasonPrereadOverflow)
		}
		info := decodeFrame(frame)
		switch info.role(x.wire, &sawMessageStart) {
		case roleDrop:
			continue
		case roleFailure:
			return a.providerFailure(reasonStreamError)
		case roleFirstPacket:
			firstPacket = true
		}
		preread = append(preread, frame...)
		stats.observe(x.wire, info)
	}
	if !a.commit() {
		return a.providerFailure(reasonTTFTTimeout)
	}
	x.proxy.router.BindSession(x.sel.GroupAlias, x.in.route.SessionID, a.cand.Key)
	a.successHeaders(resp, contentTypeSSE)
	x.w.WriteHeader(http.StatusOK)
	committedAt := x.proxy.clock.Now()

	out := &timedWriter{w: x.w, flusher: http.NewResponseController(x.w), clock: x.proxy.clock}
	outcome := a.relay(frames, out, preread, &stats)
	netGeneration := x.proxy.clock.Now().Sub(committedAt) - out.spent
	tokens := stats.generatedTokens()
	if outcome == outcomeSuccess && belowThroughputSLA(x.sel.MinThroughputP90TPS, tokens, netGeneration) {
		x.proxy.router.MarkCooldown(a.cand.Key, x.cooldown(), reasonLowThroughput)
	}
	entry := a.entry()
	entry.Outcome, entry.StatusCode, entry.TTFTMs = outcome, http.StatusOK, committedAt.Sub(x.startedAt).Milliseconds()
	entry.PromptTokens, entry.CompletionTokens = stats.inputTokens, stats.outputTokens
	x.record(entry)
	return finished
}

func (a *attempt) relay(frames *frameReader, out *timedWriter, preread []byte, stats *streamStats) string {
	x := a.x
	if err := out.writeFlush(preread); err != nil {
		return outcomeClientDisconnected
	}
	var (
		idleFired atomic.Bool
		oversized splitFrame
	)
	for {
		watchdog := x.proxy.clock.AfterFunc(idleReadTimeout, func() {
			idleFired.Store(true)
			a.cancel()
		})
		chunk, complete, err := frames.next(maxRelayFrameBytes)
		watchdog.Stop()
		exceedsRelayLimit := !complete && err == nil
		switch {
		case oversized.open || exceedsRelayLimit:
			if frame, whole := oversized.add(chunk, complete); whole {
				stats.observe(x.wire, decodeFrame(frame))
			}
		case complete:
			if info := decodeFrame(chunk); info.droppable() {
				chunk = nil
			} else {
				stats.observe(x.wire, info)
			}
		}
		if writeErr := out.writeFlush(chunk); writeErr != nil {
			return outcomeClientDisconnected
		}
		switch {
		case err == nil:
			continue
		case errors.Is(err, io.EOF) && stats.terminated:
			return outcomeSuccess
		case x.r.Context().Err() != nil:
			return outcomeClientDisconnected
		case idleFired.Load():
			return outcomeIdleTimeout
		default:
			return outcomeStreamInterrupted
		}
	}
}

func belowThroughputSLA(minTPS float64, outputTokens int, netGeneration time.Duration) bool {
	if minTPS <= 0 || outputTokens < slaMinOutputTokens || netGeneration < slaMinGeneration {
		return false
	}
	return float64(outputTokens)/netGeneration.Seconds() < slaThroughputFraction*minTPS
}

type timedWriter struct {
	w       http.ResponseWriter
	flusher *http.ResponseController
	clock   router.Clock
	spent   time.Duration
}

func (t *timedWriter) writeFlush(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	start := t.clock.Now()
	_, err := t.w.Write(b)
	if err == nil {
		if flushErr := t.flusher.Flush(); flushErr != nil && !errors.Is(flushErr, http.ErrNotSupported) {
			err = flushErr
		}
	}
	t.spent += t.clock.Now().Sub(start)
	return err
}
