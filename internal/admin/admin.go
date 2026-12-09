package admin

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hewenyu/xiaoai/internal/config"
	"github.com/hewenyu/xiaoai/internal/router"
	"github.com/hewenyu/xiaoai/internal/store"
)

const (
	apiPrefix = "/admin/api/"

	maxBodyBytes = 1 << 20
	bearerPrefix = "Bearer "

	corsAllowHeaders = "Authorization, Content-Type"
	corsAllowMethods = "GET, POST, PUT, DELETE, OPTIONS"
	originScheme     = "http"
	originLocalhost  = "localhost"
	originLoopback   = "127.0.0.1"

	codeUnauthorized  = "unauthorized"
	codeInvalidConfig = "invalid_config"
	codeInvalidBody   = "invalid_request"
	codeNotFound      = "not_found"
	codeAliasConflict = "alias_conflict"
	codeInternal      = "internal_error"

	pathID     = "id"
	queryID    = "id"
	queryKey   = "key"
	maskMarker = "****"

	maskPrefixLen = 6
	maskSuffixLen = 4
	maskMinLen    = 20
)

type API struct {
	store    *store.Store
	router   *router.Router
	password string
	now      func() time.Time
}

type Option func(*API)

func WithNow(now func() time.Time) Option {
	return func(a *API) { a.now = now }
}

func New(st *store.Store, rt *router.Router, adminPassword string, opts ...Option) *API {
	a := &API{store: st, router: rt, password: adminPassword, now: time.Now}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

func (a *API) Register(mux *http.ServeMux) {
	mux.Handle(apiPrefix, a.Handler())
}

func (a *API) Handler() http.Handler {
	routes := http.NewServeMux()
	routes.HandleFunc("GET /admin/api/settings", a.getSettings)
	routes.HandleFunc("PUT /admin/api/settings", a.putSettings)
	routes.HandleFunc("GET /admin/api/groups", a.listGroups)
	routes.HandleFunc("POST /admin/api/groups", a.createGroup)
	routes.HandleFunc("PUT /admin/api/groups", a.updateGroup)
	routes.HandleFunc("PUT /admin/api/groups/{id}", a.updateGroup)
	routes.HandleFunc("DELETE /admin/api/groups", a.deleteGroup)
	routes.HandleFunc("DELETE /admin/api/groups/{id}", a.deleteGroup)
	routes.HandleFunc("POST /admin/api/groups/{id}/block-provider", a.blockProvider)
	routes.HandleFunc("POST /admin/api/refresh", a.refresh)
	routes.HandleFunc("GET /admin/api/pools/live", a.livePools)
	routes.HandleFunc("DELETE /admin/api/cooldowns", a.clearCooldownByKey)
	routes.HandleFunc("DELETE /admin/api/cooldowns/{id}", a.clearCooldownByID)
	routes.HandleFunc("GET /admin/api/logs", a.logs)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); localOrigin(origin) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Headers", corsAllowHeaders)
			h.Set("Access-Control-Allow-Methods", corsAllowMethods)
			h.Add("Vary", "Origin")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !config.ConstantTimeEqual(bearerToken(r), a.password) {
			fail(w, http.StatusUnauthorized, codeUnauthorized, "管理密码缺失或不正确")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		routes.ServeHTTP(w, r)
	})
}

func localOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != originScheme || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return u.Hostname() == originLocalhost || u.Hostname() == originLoopback
}

func bearerToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if len(auth) < len(bearerPrefix) || !strings.EqualFold(auth[:len(bearerPrefix)], bearerPrefix) {
		return ""
	}
	return strings.TrimSpace(auth[len(bearerPrefix):])
}

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func respond(w http.ResponseWriter, status int, payload any) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(encoded)
}

func fail(w http.ResponseWriter, status int, code, message string) {
	var body errorBody
	body.Error.Code, body.Error.Message = code, message
	respond(w, status, body)
}

func failStore(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, router.ErrInvalidConfig):
		fail(w, http.StatusBadRequest, codeInvalidConfig, err.Error())
	case errors.Is(err, store.ErrAliasConflict):
		fail(w, http.StatusConflict, codeAliasConflict, err.Error())
	case errors.Is(err, store.ErrNotFound):
		fail(w, http.StatusNotFound, codeNotFound, err.Error())
	default:
		fail(w, http.StatusInternalServerError, codeInternal, err.Error())
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		fail(w, http.StatusBadRequest, codeInvalidBody, "请求体不是合法的 JSON: "+err.Error())
		return false
	}
	return true
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func resolveID(r *http.Request, fallback int64) (int64, error) {
	raw := r.PathValue(pathID)
	if raw == "" {
		raw = r.URL.Query().Get(queryID)
	}
	if raw == "" {
		if fallback <= 0 {
			return 0, errors.New("缺少路由组 id")
		}
		return fallback, nil
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("路由组 id 必须是正整数")
	}
	if fallback != 0 && fallback != id {
		return 0, errors.New("路径里的 id 和请求体里的 id 不一致")
	}
	return id, nil
}

func maskKey(key string) string {
	switch {
	case key == "":
		return ""
	case len(key) < maskMinLen:
		return maskMarker
	}
	return key[:maskPrefixLen] + maskMarker + key[len(key)-maskSuffixLen:]
}

func cooldownID(key router.EndpointKey) string {
	return base64.RawURLEncoding.EncodeToString([]byte(key))
}
