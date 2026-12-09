package admin

import (
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/hewenyu/xiaoai/internal/openrouter"
	"github.com/hewenyu/xiaoai/internal/router"
	"github.com/hewenyu/xiaoai/internal/store"
)

const (
	defaultMaxDiscountRatio = 0.5
	defaultFailoverTTFTMs   = 2500
	defaultCooldownSec      = 90
)

type settingsView struct {
	FeeMultiplier          float64 `json:"fee_multiplier"`
	PollIntervalSec        int     `json:"poll_interval_sec"`
	AllowNullTelemetry     bool    `json:"allow_null_telemetry"`
	StickyTTLSec           int     `json:"sticky_ttl_sec"`
	HasOpenRouterAPIKey    bool    `json:"has_openrouter_api_key"`
	OpenRouterAPIKeyMasked string  `json:"openrouter_api_key_masked"`
	RefreshError           string  `json:"refresh_error,omitempty"`
}

func newSettingsView(cfg router.GlobalConfig) settingsView {
	return settingsView{
		FeeMultiplier:          cfg.FeeMultiplier,
		PollIntervalSec:        cfg.PollIntervalSec,
		AllowNullTelemetry:     cfg.AllowNullTelemetry,
		StickyTTLSec:           cfg.StickyTTLSec,
		HasOpenRouterAPIKey:    cfg.OpenRouterAPIKey != "",
		OpenRouterAPIKeyMasked: maskKey(cfg.OpenRouterAPIKey),
	}
}

type settingsUpdate struct {
	OpenRouterAPIKey   *string  `json:"openrouter_api_key"`
	FeeMultiplier      *float64 `json:"fee_multiplier"`
	PollIntervalSec    *int     `json:"poll_interval_sec"`
	AllowNullTelemetry *bool    `json:"allow_null_telemetry"`
	StickyTTLSec       *int     `json:"sticky_ttl_sec"`
}

func (a *API) getSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := a.store.GetSettings(r.Context())
	if err != nil {
		failStore(w, err)
		return
	}
	respond(w, http.StatusOK, newSettingsView(cfg))
}

func (a *API) putSettings(w http.ResponseWriter, r *http.Request) {
	var update settingsUpdate
	if !decodeBody(w, r, &update) {
		return
	}
	if update.OpenRouterAPIKey != nil {
		trimmed := strings.TrimSpace(*update.OpenRouterAPIKey)
		update.OpenRouterAPIKey = &trimmed
		if trimmed == "" {
			update.OpenRouterAPIKey = nil
		}
	}
	cfg, err := a.store.UpdateSettings(r.Context(), store.SettingsPatch(update))
	if err != nil {
		failStore(w, err)
		return
	}
	view := newSettingsView(cfg)
	if cfg.OpenRouterAPIKey != "" {
		view.RefreshError = errorText(a.router.Refresh(r.Context()))
	} else {
		view.RefreshError = errorText(a.router.Recompile(r.Context()))
	}
	respond(w, http.StatusOK, view)
}

type groupView struct {
	ID                   int64                   `json:"id"`
	Alias                string                  `json:"alias"`
	Protocol             router.Protocol         `json:"protocol"`
	Enabled              bool                    `json:"enabled"`
	BaselinePrompt1M     float64                 `json:"baseline_prompt_1m"`
	BaselineCompletion1M float64                 `json:"baseline_completion_1m"`
	MaxDiscountRatio     float64                 `json:"max_discount_ratio"`
	PriceMode            openrouter.PriceMode    `json:"price_mode"`
	FailoverTTFTMs       int                     `json:"failover_ttft_ms"`
	CooldownSec          int                     `json:"cooldown_sec"`
	Models               []router.ModelCandidate `json:"models"`
	Filters              router.Filters          `json:"filters"`
	Schedule             router.Schedule         `json:"schedule"`
	BlockedProviders     []string                `json:"blocked_providers"`
	UpdatedAt            int64                   `json:"updated_at"`
	RefreshError         string                  `json:"refresh_error,omitempty"`
}

func newGroupView(g store.RoutingGroup) groupView {
	return groupView{
		ID:                   g.ID,
		Alias:                g.Alias,
		Protocol:             g.Protocol,
		Enabled:              g.Enabled,
		BaselinePrompt1M:     g.BaselinePrompt1M,
		BaselineCompletion1M: g.BaselineCompletion1M,
		MaxDiscountRatio:     g.MaxDiscountRatio,
		PriceMode:            g.PriceMode,
		FailoverTTFTMs:       g.FailoverTTFTMs,
		CooldownSec:          g.CooldownSec,
		Models:               orEmpty(g.Models),
		Filters:              g.Filters,
		Schedule:             g.Schedule,
		BlockedProviders:     orEmpty(g.BlockedProviders),
		UpdatedAt:            g.UpdatedAt,
	}
}

func (v groupView) config() router.GroupConfig {
	return router.GroupConfig{
		ID:                   v.ID,
		Alias:                v.Alias,
		Protocol:             v.Protocol,
		Enabled:              v.Enabled,
		BaselinePrompt1M:     v.BaselinePrompt1M,
		BaselineCompletion1M: v.BaselineCompletion1M,
		MaxDiscountRatio:     v.MaxDiscountRatio,
		PriceMode:            v.PriceMode,
		FailoverTTFTMs:       v.FailoverTTFTMs,
		CooldownSec:          v.CooldownSec,
		Models:               v.Models,
		Filters:              v.Filters,
		Schedule:             v.Schedule,
		BlockedProviders:     v.BlockedProviders,
	}
}

func orEmpty[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

func decodeGroup(w http.ResponseWriter, r *http.Request) (groupView, bool) {
	payload := groupView{
		Protocol:         router.ProtocolBoth,
		Enabled:          true,
		MaxDiscountRatio: defaultMaxDiscountRatio,
		PriceMode:        openrouter.PriceModeBlended,
		FailoverTTFTMs:   defaultFailoverTTFTMs,
		CooldownSec:      defaultCooldownSec,
	}
	return payload, decodeBody(w, r, &payload)
}

func (a *API) listGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := a.store.ListGroups(r.Context())
	if err != nil {
		failStore(w, err)
		return
	}
	views := make([]groupView, 0, len(groups))
	for _, g := range groups {
		views = append(views, newGroupView(g))
	}
	respond(w, http.StatusOK, struct {
		Groups []groupView `json:"groups"`
	}{views})
}

func (a *API) createGroup(w http.ResponseWriter, r *http.Request) {
	payload, ok := decodeGroup(w, r)
	if !ok {
		return
	}
	payload.ID = 0
	created, err := a.store.CreateGroup(r.Context(), payload.config())
	if err != nil {
		failStore(w, err)
		return
	}
	a.respondGroup(w, r, http.StatusCreated, created)
}

func (a *API) updateGroup(w http.ResponseWriter, r *http.Request) {
	payload, ok := decodeGroup(w, r)
	if !ok {
		return
	}
	id, err := resolveID(r, payload.ID)
	if err != nil {
		fail(w, http.StatusBadRequest, codeInvalidBody, err.Error())
		return
	}
	payload.ID = id
	updated, err := a.store.UpdateGroup(r.Context(), payload.config())
	if err != nil {
		failStore(w, err)
		return
	}
	a.respondGroup(w, r, http.StatusOK, updated)
}

func (a *API) respondGroup(w http.ResponseWriter, r *http.Request, status int, g store.RoutingGroup) {
	view := newGroupView(g)
	view.RefreshError = errorText(a.router.Recompile(r.Context()))
	respond(w, status, view)
}

func (a *API) deleteGroup(w http.ResponseWriter, r *http.Request) {
	id, err := resolveID(r, 0)
	if err != nil {
		fail(w, http.StatusBadRequest, codeInvalidBody, err.Error())
		return
	}
	if err := a.store.DeleteGroup(r.Context(), id); err != nil {
		failStore(w, err)
		return
	}
	respond(w, http.StatusOK, struct {
		Deleted      bool   `json:"deleted"`
		RefreshError string `json:"refresh_error,omitempty"`
	}{true, errorText(a.router.Recompile(r.Context()))})
}

func (a *API) blockProvider(w http.ResponseWriter, r *http.Request) {
	id, err := resolveID(r, 0)
	if err != nil {
		fail(w, http.StatusBadRequest, codeInvalidBody, err.Error())
		return
	}
	var body struct {
		Provider string `json:"provider"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	updated, err := a.store.BlockProvider(r.Context(), id, body.Provider)
	if err != nil {
		failStore(w, err)
		return
	}
	a.respondGroup(w, r, http.StatusOK, updated)
}

type snapshotStats struct {
	CompiledAt      *time.Time `json:"compiled_at"`
	NextWakeAt      *time.Time `json:"next_wake_at"`
	NextPollAt      *time.Time `json:"next_poll_at"`
	PollIntervalSec int        `json:"poll_interval_sec"`
}

func newSnapshotStats(view router.LiveView) snapshotStats {
	stats := snapshotStats{PollIntervalSec: view.PollIntervalSec}
	if !view.CompiledAt.IsZero() {
		compiledAt := view.CompiledAt.UTC()
		stats.CompiledAt = &compiledAt
	}
	if view.NextWake != nil {
		nextWake := view.NextWake.UTC()
		stats.NextWakeAt = &nextWake
	}
	if !view.NextPollAt.IsZero() {
		nextPoll := view.NextPollAt.UTC()
		stats.NextPollAt = &nextPoll
	}
	return stats
}

func (a *API) refresh(w http.ResponseWriter, r *http.Request) {
	refreshErr := a.router.Refresh(r.Context())
	view := a.router.LivePools(a.now())
	summary := struct {
		snapshotStats
		Groups       int    `json:"groups"`
		Candidates   int    `json:"candidates"`
		Rejected     int    `json:"rejected"`
		FetchErrors  int    `json:"fetch_errors"`
		RefreshError string `json:"refresh_error,omitempty"`
	}{snapshotStats: newSnapshotStats(view), Groups: len(view.Pools), RefreshError: errorText(refreshErr)}
	for _, pool := range view.Pools {
		summary.Candidates += len(pool.Entries)
		summary.Rejected += len(pool.Rejected)
		summary.FetchErrors += len(pool.FetchErrors)
	}
	respond(w, http.StatusOK, summary)
}

type poolEntryView struct {
	Rank                  int                 `json:"rank"`
	Key                   router.EndpointKey  `json:"key"`
	ModelID               string              `json:"model_id"`
	Tier                  int                 `json:"tier"`
	ProviderTag           string              `json:"provider_tag"`
	ProviderName          string              `json:"provider_name"`
	Quantization          string              `json:"quantization"`
	MaxPrice              openrouter.MaxPrice `json:"max_price"`
	BarePrompt1M          float64             `json:"bare_prompt_1m"`
	BareCompletion1M      float64             `json:"bare_completion_1m"`
	RealPrompt1M          float64             `json:"real_prompt_1m"`
	RealCompletion1M      float64             `json:"real_completion_1m"`
	WeightedRealCost1M    float64             `json:"weighted_real_cost_1m"`
	WeightedDiscountRatio float64             `json:"weighted_discount_ratio"`
	HasCompleteTelemetry  bool                `json:"has_complete_telemetry"`
	Uptime                *float64            `json:"uptime"`
	LatencyP90Ms          *float64            `json:"latency_p90_ms"`
	ThroughputP90         *float64            `json:"throughput_p90"`
	ContextLength         int                 `json:"context_length"`
	MaxCompletionTokens   *int                `json:"max_completion_tokens"`
	MaxPromptTokens       *int                `json:"max_prompt_tokens"`
	ClosingInSec          *int                `json:"closing_in_sec"`
	CoolingDown           bool                `json:"cooling_down"`
	CooldownRemainingSec  int                 `json:"cooldown_remaining_sec"`
	CooldownReason        string              `json:"cooldown_reason"`
}

type rejectedView struct {
	ModelID      string `json:"model_id"`
	Tier         int    `json:"tier"`
	ProviderTag  string `json:"provider_tag"`
	ProviderName string `json:"provider_name"`
	Quantization string `json:"quantization"`
	Reason       string `json:"reason"`
	Detail       string `json:"detail"`
}

type fetchErrorView struct {
	ModelID string `json:"model_id"`
	Error   string `json:"error"`
}

type poolView struct {
	GroupID        int64                `json:"group_id"`
	Alias          string               `json:"alias"`
	Protocol       router.Protocol      `json:"protocol"`
	PriceMode      openrouter.PriceMode `json:"price_mode"`
	Enabled        bool                 `json:"enabled"`
	ScheduleActive bool                 `json:"schedule_active"`
	ConfigError    string               `json:"config_error"`
	Entries        []poolEntryView      `json:"entries"`
	Rejected       []rejectedView       `json:"rejected"`
	FetchErrors    []fetchErrorView     `json:"fetch_errors"`
}

type cooldownView struct {
	ID           string             `json:"id"`
	Key          router.EndpointKey `json:"key"`
	Until        time.Time          `json:"until"`
	RemainingSec int                `json:"remaining_sec"`
	Reason       string             `json:"reason"`
}

func newPoolView(pool router.PoolView) poolView {
	view := poolView{
		GroupID:        pool.GroupID,
		Alias:          pool.Alias,
		Protocol:       pool.Protocol,
		PriceMode:      pool.PriceMode,
		Enabled:        pool.Enabled,
		ScheduleActive: pool.ScheduleActive,
		ConfigError:    pool.ConfigError,
		Entries:        make([]poolEntryView, 0, len(pool.Entries)),
		Rejected:       make([]rejectedView, 0, len(pool.Rejected)),
		FetchErrors:    make([]fetchErrorView, 0, len(pool.FetchErrors)),
	}
	for _, e := range pool.Entries {
		c := e.Candidate
		view.Entries = append(view.Entries, poolEntryView{
			Rank:                  e.Rank,
			Key:                   c.Key,
			ModelID:               c.ModelID,
			Tier:                  c.Tier,
			ProviderTag:           c.ProviderTag,
			ProviderName:          c.ProviderName,
			Quantization:          c.Quantization,
			MaxPrice:              c.MaxPrice,
			BarePrompt1M:          c.BarePrompt1M,
			BareCompletion1M:      c.BareCompletion1M,
			RealPrompt1M:          c.RealPrompt1M,
			RealCompletion1M:      c.RealCompletion1M,
			WeightedRealCost1M:    c.WeightedRealCost1M,
			WeightedDiscountRatio: c.WeightedDiscountRatio,
			HasCompleteTelemetry:  c.HasCompleteTelemetry,
			Uptime:                c.Uptime,
			LatencyP90Ms:          c.LatencyP90Ms,
			ThroughputP90:         c.ThroughputP90,
			ContextLength:         c.ContextLength,
			MaxCompletionTokens:   c.MaxCompletionTokens,
			MaxPromptTokens:       c.MaxPromptTokens,
			ClosingInSec:          e.ClosingInSec,
			CoolingDown:           e.CoolingDown,
			CooldownRemainingSec:  e.CooldownRemainingSec,
			CooldownReason:        e.CooldownReason,
		})
	}
	for _, rejected := range pool.Rejected {
		view.Rejected = append(view.Rejected, rejectedView(rejected))
	}
	for _, fetchErr := range pool.FetchErrors {
		view.FetchErrors = append(view.FetchErrors, fetchErrorView(fetchErr))
	}
	return view
}

func (a *API) livePools(w http.ResponseWriter, _ *http.Request) {
	now := a.now()
	live := a.router.LivePools(now)
	body := struct {
		snapshotStats
		Now       time.Time      `json:"now"`
		Pools     []poolView     `json:"pools"`
		Cooldowns []cooldownView `json:"cooldowns"`
	}{
		snapshotStats: newSnapshotStats(live),
		Now:           now.UTC(),
		Pools:         make([]poolView, 0, len(live.Pools)),
		Cooldowns:     []cooldownView{},
	}
	for _, pool := range live.Pools {
		body.Pools = append(body.Pools, newPoolView(pool))
	}
	for _, entry := range a.router.ListCooldowns(now) {
		body.Cooldowns = append(body.Cooldowns, cooldownView{
			ID:           cooldownID(entry.Key),
			Key:          entry.Key,
			Until:        entry.Until.UTC(),
			RemainingSec: entry.RemainingSec,
			Reason:       entry.Reason,
		})
	}
	respond(w, http.StatusOK, body)
}

func (a *API) clearCooldownByKey(w http.ResponseWriter, r *http.Request) {
	a.clearCooldown(w, r.URL.Query().Get(queryKey))
}

func (a *API) clearCooldownByID(w http.ResponseWriter, r *http.Request) {
	decoded, err := base64.RawURLEncoding.DecodeString(r.PathValue(pathID))
	if err != nil {
		fail(w, http.StatusBadRequest, codeInvalidBody, "冷却键 id 不是 Base64 RawURL 编码")
		return
	}
	a.clearCooldown(w, string(decoded))
}

func (a *API) clearCooldown(w http.ResponseWriter, key string) {
	if key == "" {
		fail(w, http.StatusBadRequest, codeInvalidBody, "缺少冷却键")
		return
	}
	respond(w, http.StatusOK, struct {
		Cleared bool `json:"cleared"`
	}{a.router.ClearCooldown(router.EndpointKey(key))})
}

type logView struct {
	Time             time.Time `json:"time"`
	RequestID        string    `json:"request_id"`
	GroupAlias       string    `json:"group_alias"`
	Protocol         string    `json:"protocol"`
	SessionID        string    `json:"session_id"`
	ModelID          string    `json:"model_id"`
	ProviderTag      string    `json:"provider_tag"`
	Quantization     string    `json:"quantization"`
	Outcome          string    `json:"outcome"`
	Error            string    `json:"error"`
	StatusCode       int       `json:"status_code"`
	Attempts         int       `json:"attempts"`
	Hop              int       `json:"hop"`
	DiscountRatio    float64   `json:"discount_ratio"`
	Stream           bool      `json:"stream"`
	TTFTMs           int64     `json:"ttft_ms"`
	DurationMs       int64     `json:"duration_ms"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
}

func (a *API) logs(w http.ResponseWriter, _ *http.Request) {
	entries := a.router.ListLogs()
	views := make([]logView, 0, len(entries))
	for _, entry := range entries {
		entry.Time = entry.Time.UTC()
		views = append(views, logView(entry))
	}
	respond(w, http.StatusOK, struct {
		Logs []logView `json:"logs"`
	}{views})
}
