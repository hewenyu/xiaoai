package proxy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/hewenyu/xiaoai/internal/config"
	"github.com/hewenyu/xiaoai/internal/openrouter"
	"github.com/hewenyu/xiaoai/internal/router"
)

const (
	fieldModel          = "model"
	fieldProvider       = "provider"
	fieldSessionID      = "session_id"
	fieldStream         = "stream"
	fieldTools          = "tools"
	fieldPromptCacheKey = "prompt_cache_key"
	fieldMetadata       = "metadata"
	fieldModels         = "models"
	fieldRoute          = "route"
	fieldFallbacks      = "fallbacks"
	fieldType           = "type"
	fieldError          = "error"
	fieldStatus         = "status"
	fieldUsage          = "usage"

	headerSessionID    = "X-Session-Id"
	headerSessionIDAlt = "Session-Id"

	base64RunThreshold = 16384
	base64RunCap       = 4800
	bytesPerToken      = 3
	maxTokenCount      = math.MaxInt32

	dataCollectionDeny = "deny"
	jsonNull           = "null"
)

var errInvalidBody = errors.New("请求体不合法")

type inboundRequest struct {
	fields map[string]json.RawMessage
	stream bool
	route  router.RouteRequest
}

func parseInbound(w wire, header http.Header, body []byte) (*inboundRequest, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, fmt.Errorf("%w: 不是 JSON 对象", errInvalidBody)
	}
	in := &inboundRequest{fields: fields, route: router.RouteRequest{Protocol: w.protocol}}
	if err := json.Unmarshal(fields[fieldModel], &in.route.Model); err != nil || in.route.Model == "" {
		return nil, fmt.Errorf("%w: 顶层 model 必须是非空字符串", errInvalidBody)
	}
	if raw, ok := fields[fieldStream]; ok {
		if err := json.Unmarshal(raw, &in.stream); err != nil {
			return nil, fmt.Errorf("%w: stream 必须是布尔值", errInvalidBody)
		}
	}
	maxOutput, err := tokenCount(fields[w.maxTokensField])
	if err != nil {
		return nil, fmt.Errorf("%w: %s 必须是不为负的整数", errInvalidBody, w.maxTokensField)
	}
	in.route.MaxOutputTokens = maxOutput
	in.route.HasTools = nonEmptyArray(fields[fieldTools])
	in.route.HasStructuredOutput = hasStructuredOutput(fields[w.structuredField])
	in.route.EstPromptTokens = effectiveBodyLen(body) / bytesPerToken
	in.route.SessionID = router.NormalizeSessionID(sessionIDOf(w, header, fields))
	return in, nil
}

func tokenCount(raw json.RawMessage) (int, error) {
	if literal := bytes.TrimSpace(raw); len(literal) == 0 || string(literal) == jsonNull {
		return 0, nil
	}
	var v float64
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, err
	}
	if v < 0 || v > maxTokenCount || v != math.Trunc(v) {
		return 0, errInvalidBody
	}
	return int(v), nil
}

func absentJSON(raw json.RawMessage) bool {
	switch string(bytes.TrimSpace(raw)) {
	case "", jsonNull, `""`, "{}", "[]":
		return true
	}
	return false
}

func nonEmptyArray(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) < 2 || raw[0] != '[' {
		return false
	}
	return !bytes.HasPrefix(bytes.TrimSpace(raw[1:]), []byte{']'})
}

func hasStructuredOutput(raw json.RawMessage) bool {
	var parent struct {
		Format struct {
			Type *string `json:"type"`
		} `json:"format"`
	}
	if json.Unmarshal(raw, &parent) != nil || parent.Format.Type == nil {
		return false
	}
	return *parent.Format.Type != formatText
}

func effectiveBodyLen(body []byte) int {
	total, run := 0, 0
	for _, b := range body {
		if isBase64Byte(b) {
			run++
			continue
		}
		total += cappedRun(run) + 1
		run = 0
	}
	return total + cappedRun(run)
}

func cappedRun(run int) int {
	if run > base64RunThreshold {
		return base64RunCap
	}
	return run
}

func isBase64Byte(b byte) bool {
	switch {
	case b >= 'A' && b <= 'Z', b >= 'a' && b <= 'z', b >= '0' && b <= '9':
		return true
	}
	return b == '+' || b == '/' || b == '=' || b == '-' || b == '_'
}

func sessionIDOf(w wire, header http.Header, fields map[string]json.RawMessage) string {
	for _, name := range []string{headerSessionID, headerSessionIDAlt} {
		if id := header.Get(name); id != "" {
			return id
		}
	}
	for _, name := range []string{fieldSessionID, fieldPromptCacheKey} {
		if id := jsonString(fields[name]); id != "" {
			return id
		}
	}
	var metadata struct {
		UserID json.RawMessage `json:"user_id"`
	}
	if json.Unmarshal(fields[fieldMetadata], &metadata) == nil {
		if id := jsonString(metadata.UserID); id != "" {
			return id
		}
	}
	return conversationFingerprint(fields[w.systemField], fields[w.itemsField])
}

func jsonString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func conversationFingerprint(system, items json.RawMessage) string {
	if absentJSON(system) {
		system = nil
	}
	first := firstItem(items)
	if len(system) == 0 && len(first) == 0 {
		return ""
	}
	sum := sha256.New()
	sum.Write(system)
	sum.Write([]byte{0})
	sum.Write(first)
	return hex.EncodeToString(sum.Sum(nil))
}

func firstItem(items json.RawMessage) json.RawMessage {
	items = bytes.TrimSpace(items)
	if absentJSON(items) {
		return nil
	}
	if items[0] != '[' {
		return items
	}
	dec := json.NewDecoder(bytes.NewReader(items))
	if _, err := dec.Token(); err != nil || !dec.More() {
		return nil
	}
	var first json.RawMessage
	if err := dec.Decode(&first); err != nil {
		return nil
	}
	return first
}

type providerLock struct {
	Only              []string            `json:"only"`
	AllowFallbacks    bool                `json:"allow_fallbacks"`
	Quantizations     []string            `json:"quantizations,omitempty"`
	RequireParameters bool                `json:"require_parameters"`
	DataCollection    string              `json:"data_collection"`
	MaxPrice          openrouter.MaxPrice `json:"max_price"`
}

func (in *inboundRequest) upstreamBody(cand router.Candidate) ([]byte, error) {
	lock := providerLock{
		Only:              []string{cand.ProviderTag},
		RequireParameters: true,
		DataCollection:    dataCollectionDeny,
		MaxPrice: openrouter.MaxPrice{
			Prompt:     cand.MaxPrice.Prompt,
			Completion: cand.MaxPrice.Completion,
		},
	}
	if cand.Quantization != "" && cand.Quantization != openrouter.QuantizationUnknown {
		lock.Quantizations = []string{cand.Quantization}
	}
	fields := maps.Clone(in.fields)
	for _, name := range []string{fieldModels, fieldRoute, fieldFallbacks} {
		delete(fields, name)
	}
	overrides := map[string]any{fieldModel: cand.ModelID, fieldProvider: lock}
	if in.route.SessionID != "" {
		overrides[fieldSessionID] = in.route.SessionID
	}
	for name, value := range overrides {
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("编码顶层字段 %s: %w", name, err)
		}
		fields[name] = encoded
	}
	return encodeObject(fields)
}

func encodeObject(fields map[string]json.RawMessage) ([]byte, error) {
	var out bytes.Buffer
	keys := json.NewEncoder(&out)
	keys.SetEscapeHTML(false)
	out.WriteByte('{')
	for i, name := range slices.Sorted(maps.Keys(fields)) {
		if i > 0 {
			out.WriteByte(',')
		}
		if err := keys.Encode(name); err != nil {
			return nil, fmt.Errorf("编码字段名 %q: %w", name, err)
		}
		out.Truncate(out.Len() - 1)
		out.WriteByte(':')
		out.Write(fields[name])
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

func upstreamHeader(in http.Header, apiKey string) http.Header {
	named := make(map[string]struct{})
	for _, value := range in.Values(headerConnection) {
		for token := range strings.SplitSeq(value, ",") {
			named[http.CanonicalHeaderKey(strings.TrimSpace(token))] = struct{}{}
		}
	}
	out := make(http.Header, len(in)+2)
	for name, values := range in {
		canonical := http.CanonicalHeaderKey(name)
		if _, dropped := named[canonical]; dropped || notForwarded(canonical) {
			continue
		}
		out[canonical] = append(out[canonical], values...)
	}
	out.Set(headerContentType, contentTypeJSON)
	out.Set(headerAuthorization, config.BearerHeader(apiKey))
	return out
}

const (
	headerConnection  = "Connection"
	headerContentType = "Content-Type"
	contentTypeJSON   = "application/json"
	contentTypeSSE    = "text/event-stream"
)

func notForwarded(canonical string) bool {
	switch canonical {
	case "Accept-Encoding", headerAuthorization, headerAPIKey, "Host", "Content-Length", "Cookie",
		headerConnection, "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"Te", "Trailer", "Transfer-Encoding", "Upgrade":
		return true
	}
	return false
}
