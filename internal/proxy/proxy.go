package proxy

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hewenyu/xiaoai/internal/config"
	"github.com/hewenyu/xiaoai/internal/openrouter"
	"github.com/hewenyu/xiaoai/internal/router"
)

const (
	bytesPerMiB           = 1 << 20
	maxRequestBodyBytes   = 32 * bytesPerMiB
	maxUpstreamBodyBytes  = 32 << 20
	maxErrorBodyBytes     = 1 << 20
	maxPrereadBytes       = 2 << 20
	maxRelayFrameBytes    = 4 << 20
	streamReadBufferBytes = 32 << 10

	idleReadTimeout              = 180 * time.Second
	nonStreamTimeout             = 180 * time.Second
	upstreamIdleConnTimeout      = 90 * time.Second
	upstreamMaxIdleConnsPerHost  = 64
	estimatedBytesPerOutputToken = 4

	slaMinOutputTokens    = 64
	slaMinGeneration      = 500 * time.Millisecond
	slaThroughputFraction = 0.5

	modelsOwner  = "or-arbiter"
	objectList   = "list"
	objectModel  = "model"
	maxHeaderLen = 256
)

type Proxy struct {
	router         *router.Router
	internalAPIKey string
	baseURL        string
	client         *http.Client
	clock          router.Clock
}

type Option func(*Proxy)

func WithBaseURL(baseURL string) Option {
	return func(p *Proxy) { p.baseURL = strings.TrimRight(baseURL, "/") }
}

func WithClock(clock router.Clock) Option {
	return func(p *Proxy) { p.clock = clock }
}

func New(rt *router.Router, internalAPIKey string, opts ...Option) *Proxy {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = upstreamMaxIdleConnsPerHost
	transport.IdleConnTimeout = upstreamIdleConnTimeout
	p := &Proxy{
		router:         rt,
		internalAPIKey: internalAPIKey,
		baseURL:        openrouter.DefaultBaseURL,
		clock:          router.SystemClock(),
		client: &http.Client{
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

func (p *Proxy) Register(mux *http.ServeMux) {
	mux.Handle("POST /v1/messages", p.forward(messagesWire()))
	mux.Handle("POST /v1/responses", p.forward(responsesWire()))
	mux.HandleFunc("GET /v1/models", p.models)
}

func (p *Proxy) forward(w wire) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !config.ConstantTimeEqual(w.credential(r), p.internalAPIKey) {
			writeJSON(rw, errAuthentication.shape().status, w.errorBody(errAuthentication, "密钥缺失或不正确"))
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, maxRequestBodyBytes))
		if err != nil {
			kind, message := errInvalidRequest, "读取请求体失败"
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				kind, message = errRequestTooLarge, fmt.Sprintf("请求体超过 %d MiB", maxRequestBodyBytes/bytesPerMiB)
			}
			writeJSON(rw, kind.shape().status, w.errorBody(kind, message))
			return
		}
		in, err := parseInbound(w, r.Header, body)
		if err != nil {
			writeJSON(rw, errInvalidRequest.shape().status, w.errorBody(errInvalidRequest, err.Error()))
			return
		}
		x := &exchange{
			proxy:     p,
			wire:      w,
			w:         rw,
			r:         r,
			in:        in,
			requestID: rand.Text(),
			startedAt: p.clock.Now(),
		}
		x.run()
	})
}

type modelList struct {
	Object string      `json:"object"`
	Data   []modelItem `json:"data"`
}

type modelItem struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

func (p *Proxy) models(rw http.ResponseWriter, r *http.Request) {
	w := responsesWire()
	if r.Header.Get(headerAPIKey) != "" {
		w = messagesWire()
	}
	if !config.ConstantTimeEqual(messagesWire().credential(r), p.internalAPIKey) {
		writeJSON(rw, errAuthentication.shape().status, w.errorBody(errAuthentication, "密钥缺失或不正确"))
		return
	}
	list := modelList{Object: objectList, Data: []modelItem{}}
	if snap := p.router.Snapshot(); snap != nil && p.router.OpenRouterAPIKey() != "" {
		created := snap.CompiledAt().Unix()
		for _, active := range p.router.ActiveModels(p.clock.Now()) {
			list.Data = append(list.Data, modelItem{ID: active.Alias, Object: objectModel, Created: created, OwnedBy: modelsOwner})
		}
	}
	encoded, err := json.Marshal(list)
	if err != nil {
		http.Error(rw, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	writeJSON(rw, http.StatusOK, encoded)
}

func writeJSON(rw http.ResponseWriter, status int, body []byte) {
	rw.Header().Set(headerContentType, contentTypeJSON)
	rw.WriteHeader(status)
	_, _ = rw.Write(body)
}
