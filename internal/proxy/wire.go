package proxy

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/hewenyu/xiaoai/internal/router"
)

const (
	headerAPIKey        = "X-Api-Key"
	headerAuthorization = "Authorization"
	bearerPrefix        = "Bearer "

	eventPing              = "ping"
	eventError             = "error"
	eventMessageStart      = "message_start"
	eventMessageDelta      = "message_delta"
	eventMessageStop       = "message_stop"
	eventResponseCreated   = "response.created"
	eventResponseQueued    = "response.queued"
	eventResponseProgress  = "response.in_progress"
	eventResponseCompleted = "response.completed"
	eventResponseIncompl   = "response.incomplete"
	eventResponseFailed    = "response.failed"

	statusFailed = "failed"
	formatText   = "text"
)

type wire struct {
	protocol        router.Protocol
	upstreamPath    string
	maxTokensField  string
	structuredField string
	systemField     string
	itemsField      string
	acceptsAPIKey   bool
}

func messagesWire() wire {
	return wire{
		protocol:        router.ProtocolMessages,
		upstreamPath:    "/api/v1/messages",
		maxTokensField:  "max_tokens",
		structuredField: "output_config",
		systemField:     "system",
		itemsField:      "messages",
		acceptsAPIKey:   true,
	}
}

func responsesWire() wire {
	return wire{
		protocol:        router.ProtocolResponses,
		upstreamPath:    "/api/v1/responses",
		maxTokensField:  "max_output_tokens",
		structuredField: "text",
		systemField:     "instructions",
		itemsField:      "input",
	}
}

func (w wire) credential(r *http.Request) string {
	if w.acceptsAPIKey {
		if key := r.Header.Get(headerAPIKey); key != "" {
			return key
		}
	}
	return bearerToken(r)
}

func bearerToken(r *http.Request) string {
	auth := r.Header.Get(headerAuthorization)
	if len(auth) < len(bearerPrefix) || !strings.EqualFold(auth[:len(bearerPrefix)], bearerPrefix) {
		return ""
	}
	return strings.TrimSpace(auth[len(bearerPrefix):])
}

type frameRole int

const (
	roleDrop frameRole = iota
	roleHandshake
	roleFirstPacket
	roleFailure
)

func (w wire) frameRole(event string, sawMessageStart *bool) frameRole {
	if event == "" {
		return roleHandshake
	}
	if w.protocol == router.ProtocolMessages {
		switch event {
		case eventMessageStart:
			*sawMessageStart = true
			return roleHandshake
		case eventMessageDelta:
			return roleHandshake
		case eventMessageStop:
			if !*sawMessageStart {
				return roleFailure
			}
		}
		return roleFirstPacket
	}
	switch event {
	case eventResponseCreated, eventResponseProgress, eventResponseQueued:
		return roleHandshake
	}
	return roleFirstPacket
}

func (w wire) terminalEvent(event string) bool {
	if w.protocol == router.ProtocolMessages {
		return event == eventMessageStop
	}
	return event == eventResponseCompleted || event == eventResponseIncompl
}

type errorKind int

const (
	errAuthentication errorKind = iota
	errInvalidRequest
	errRequestTooLarge
	errModelNotFound
	errEmptyPool
	errAllCandidatesFailed
	errUpstreamAccount
	errUpstreamRejected
)

type errorShape struct {
	status        int
	anthropicType string
	openAIType    string
	openAICode    string
}

func (k errorKind) shape() errorShape {
	switch k {
	case errAuthentication:
		return errorShape{http.StatusUnauthorized, "authentication_error", "invalid_request_error", "invalid_api_key"}
	case errInvalidRequest:
		return errorShape{http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "invalid_request"}
	case errRequestTooLarge:
		return errorShape{http.StatusRequestEntityTooLarge, "request_too_large", "invalid_request_error", "request_too_large"}
	case errModelNotFound:
		return errorShape{http.StatusNotFound, "not_found_error", "invalid_request_error", "model_not_found"}
	case errEmptyPool:
		return errorShape{http.StatusServiceUnavailable, "overloaded_error", "budget_circuit_breaker", "no_discounted_endpoint"}
	case errAllCandidatesFailed:
		return errorShape{http.StatusServiceUnavailable, "overloaded_error", "budget_circuit_breaker", failAllCandidatesFailed}
	case errUpstreamAccount:
		return errorShape{http.StatusBadGateway, "api_error", "upstream_error", failUpstreamAccount}
	default:
		return errorShape{http.StatusBadRequest, "invalid_request_error", "invalid_request_error", "upstream_rejected"}
	}
}

type anthropicError struct {
	Type  string `json:"type"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

type openAIError struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	} `json:"error"`
}

func (w wire) errorBody(kind errorKind, message string) []byte {
	shape := kind.shape()
	var payload any
	if w.protocol == router.ProtocolMessages {
		body := anthropicError{Type: eventError}
		body.Error.Type, body.Error.Message = shape.anthropicType, message
		payload = body
	} else {
		var body openAIError
		body.Error.Message, body.Error.Type, body.Error.Code = message, shape.openAIType, shape.openAICode
		payload = body
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return []byte(`{}`)
	}
	return encoded
}
