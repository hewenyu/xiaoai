package router

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/hewenyu/xiaoai/internal/openrouter"
)

type Protocol string

const (
	ProtocolMessages  Protocol = "messages"
	ProtocolResponses Protocol = "responses"
	ProtocolBoth      Protocol = "both"

	DefaultGraceBufferSec = 15
	MaxGraceBufferSec     = 3600
	MinPollIntervalSec    = 5
	MaxPollIntervalSec    = 86400
	MaxStickyTTLSec       = 7 * 86400
	MaxCooldownSec        = 86400
	MaxFailoverTTFTMs     = 600_000
	MaxDiscountRatioLimit = 1.0
	MinFeeMultiplier      = 0.01
	MaxFeeMultiplier      = 100.0
	MaxUptimePercent      = 100.0

	maxAliasLen = 128
)

var ErrInvalidConfig = errors.New("配置不合法")

func (p Protocol) Serves(request Protocol) bool {
	if request != ProtocolMessages && request != ProtocolResponses {
		return false
	}
	return p == ProtocolBoth || p == request
}

type GlobalConfig struct {
	OpenRouterAPIKey   string
	FeeMultiplier      float64
	PollIntervalSec    int
	AllowNullTelemetry bool
	StickyTTLSec       int
}

func (g GlobalConfig) Validate() error {
	switch {
	case !(g.FeeMultiplier >= MinFeeMultiplier && g.FeeMultiplier <= MaxFeeMultiplier):
		return invalidf("fee_multiplier 必须在 %v 到 %v 之间，得到 %v", MinFeeMultiplier, MaxFeeMultiplier, g.FeeMultiplier)
	case g.PollIntervalSec < MinPollIntervalSec || g.PollIntervalSec > MaxPollIntervalSec:
		return invalidf("poll_interval_sec 必须在 %d 到 %d 之间，得到 %d", MinPollIntervalSec, MaxPollIntervalSec, g.PollIntervalSec)
	case g.StickyTTLSec < 0 || g.StickyTTLSec > MaxStickyTTLSec:
		return invalidf("sticky_ttl_sec 必须在 0 到 %d 之间，得到 %d", MaxStickyTTLSec, g.StickyTTLSec)
	}
	return nil
}

func (g GlobalConfig) pollInterval() time.Duration {
	if g.PollIntervalSec < MinPollIntervalSec || g.PollIntervalSec > MaxPollIntervalSec {
		return defaultPollInterval
	}
	return time.Duration(g.PollIntervalSec) * time.Second
}

func (g GlobalConfig) stickyTTL() time.Duration {
	if g.StickyTTLSec < 0 || g.StickyTTLSec > MaxStickyTTLSec {
		return 0
	}
	return time.Duration(g.StickyTTLSec) * time.Second
}

type ModelCandidate struct {
	ModelID string `json:"model_id"`
	Tier    int    `json:"tier"`
}

type Filters struct {
	MinContextLength     int      `json:"min_context_length,omitempty"`
	AllowedQuantizations []string `json:"allowed_quantizations,omitempty"`
	ToolsQuantizations   []string `json:"tools_quantizations,omitempty"`
	MinUptime            float64  `json:"min_uptime,omitempty"`
	MaxTTFTP90Ms         float64  `json:"max_ttft_p90_ms,omitempty"`
	MinThroughputP90TPS  float64  `json:"min_throughput_p90_tps,omitempty"`
}

type ScheduleWindow struct {
	UTCDays  []string `json:"utc_days,omitempty"`
	UTCStart *int     `json:"utc_start,omitempty"`
	UTCEnd   *int     `json:"utc_end,omitempty"`
}

type Schedule struct {
	ValidFrom      *int64           `json:"valid_from,omitempty"`
	ValidUntil     *int64           `json:"valid_until,omitempty"`
	GraceBufferSec *int             `json:"grace_buffer_sec,omitempty"`
	UTCDays        []string         `json:"utc_days,omitempty"`
	UTCStart       *int             `json:"utc_start,omitempty"`
	UTCEnd         *int             `json:"utc_end,omitempty"`
	Windows        []ScheduleWindow `json:"windows,omitempty"`
}

type GroupConfig struct {
	ID                   int64
	Alias                string
	Protocol             Protocol
	Enabled              bool
	BaselinePrompt1M     float64
	BaselineCompletion1M float64
	MaxDiscountRatio     float64
	PriceMode            openrouter.PriceMode
	FailoverTTFTMs       int
	CooldownSec          int
	Models               []ModelCandidate
	Filters              Filters
	Schedule             Schedule
	BlockedProviders     []string
}

type ConfigSource interface {
	RouterConfig(ctx context.Context) (GlobalConfig, []GroupConfig, error)
}

type EndpointFetcher interface {
	ListEndpoints(ctx context.Context, apiKey, modelID string) ([]openrouter.Endpoint, error)
}

func (g GroupConfig) Validate() error {
	if strings.TrimSpace(g.Alias) == "" {
		return invalidf("alias 不能为空")
	}
	if len(g.Alias) > maxAliasLen {
		return invalidf("alias 超过 %d 字节", maxAliasLen)
	}
	switch g.Protocol {
	case ProtocolMessages, ProtocolResponses, ProtocolBoth:
	default:
		return invalidf("protocol 必须是 messages、responses 或 both，得到 %q", g.Protocol)
	}
	switch g.PriceMode {
	case openrouter.PriceModeStrict, openrouter.PriceModeBlended:
	default:
		return invalidf("price_mode 必须是 strict 或 blended，得到 %q", g.PriceMode)
	}
	switch {
	case !positiveFinite(g.BaselinePrompt1M):
		return invalidf("baseline_prompt_1m 必须大于 0，得到 %v", g.BaselinePrompt1M)
	case !positiveFinite(g.BaselineCompletion1M):
		return invalidf("baseline_completion_1m 必须大于 0，得到 %v", g.BaselineCompletion1M)
	case !(g.MaxDiscountRatio > 0) || g.MaxDiscountRatio > MaxDiscountRatioLimit:
		return invalidf("max_discount_ratio 必须在 (0, %v] 内，得到 %v", MaxDiscountRatioLimit, g.MaxDiscountRatio)
	case g.FailoverTTFTMs < 1 || g.FailoverTTFTMs > MaxFailoverTTFTMs:
		return invalidf("failover_ttft_ms 必须在 1 到 %d 之间，得到 %d", MaxFailoverTTFTMs, g.FailoverTTFTMs)
	case g.CooldownSec < 0 || g.CooldownSec > MaxCooldownSec:
		return invalidf("cooldown_sec 必须在 0 到 %d 之间，得到 %d", MaxCooldownSec, g.CooldownSec)
	case len(g.Models) == 0:
		return invalidf("候选模型列表不能为空")
	}
	seen := make(map[string]struct{}, len(g.Models))
	for _, m := range g.Models {
		if _, _, err := openrouter.SplitModelID(m.ModelID); err != nil {
			return invalidf("%v", err)
		}
		if m.Tier < 1 {
			return invalidf("模型 %s 的 tier 必须不小于 1，得到 %d", m.ModelID, m.Tier)
		}
		if _, dup := seen[m.ModelID]; dup {
			return invalidf("模型 %s 在候选列表里重复", m.ModelID)
		}
		seen[m.ModelID] = struct{}{}
	}
	f := g.Filters
	if f.MinContextLength < 0 {
		return invalidf("filters 的 min_context_length 不能为负，得到 %d", f.MinContextLength)
	}
	for _, threshold := range []struct {
		name  string
		value float64
	}{
		{"min_uptime", f.MinUptime},
		{"max_ttft_p90_ms", f.MaxTTFTP90Ms},
		{"min_throughput_p90_tps", f.MinThroughputP90TPS},
	} {
		if threshold.value < 0 || math.IsNaN(threshold.value) || math.IsInf(threshold.value, 0) {
			return invalidf("filters 的 %s 必须是不为负的有限数，得到 %v", threshold.name, threshold.value)
		}
	}
	if f.MinUptime > MaxUptimePercent {
		return invalidf("filters 的 min_uptime 不能超过 %v，得到 %v", MaxUptimePercent, f.MinUptime)
	}
	if _, err := g.Schedule.compile(); err != nil {
		return err
	}
	return nil
}

func positiveFinite(v float64) bool { return v > 0 && !math.IsInf(v, 0) }

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidConfig, fmt.Sprintf(format, args...))
}

type compiledSchedule struct {
	hasFrom, hasUntil bool
	from, until       time.Time
	grace             time.Duration
	top               openrouter.UTCWindow
	windows           []openrouter.UTCWindow
}

func (s Schedule) compile() (compiledSchedule, error) {
	c := compiledSchedule{grace: DefaultGraceBufferSec * time.Second}
	if s.GraceBufferSec != nil {
		if *s.GraceBufferSec < 0 || *s.GraceBufferSec > MaxGraceBufferSec {
			return compiledSchedule{}, invalidf("grace_buffer_sec 必须在 0 到 %d 之间，得到 %d", MaxGraceBufferSec, *s.GraceBufferSec)
		}
		c.grace = time.Duration(*s.GraceBufferSec) * time.Second
	}
	if s.ValidFrom != nil {
		c.hasFrom, c.from = true, time.Unix(*s.ValidFrom, 0)
	}
	if s.ValidUntil != nil {
		c.hasUntil, c.until = true, time.Unix(*s.ValidUntil, 0)
	}
	if c.hasFrom && c.hasUntil && !c.from.Before(c.until) {
		return compiledSchedule{}, invalidf("valid_from 必须早于 valid_until")
	}
	var err error
	if c.top, err = compileRuleWindow(s.UTCDays, s.UTCStart, s.UTCEnd); err != nil {
		return compiledSchedule{}, err
	}
	for i, w := range s.Windows {
		window, err := compileRuleWindow(w.UTCDays, w.UTCStart, w.UTCEnd)
		if err != nil {
			return compiledSchedule{}, fmt.Errorf("windows[%d]: %w", i, err)
		}
		c.windows = append(c.windows, window)
	}
	return c, nil
}

func compileRuleWindow(days []string, start, end *int) (openrouter.UTCWindow, error) {
	window, err := openrouter.NewUTCWindow(days, start, end)
	if err != nil {
		return openrouter.UTCWindow{}, invalidf("%v", err)
	}
	if window.Empty() || window.WrapsMidnight() {
		return openrouter.UTCWindow{}, invalidf("规则时间窗的 utc_start 必须早于 utc_end；跨 UTC 零点的窗口拆成两个子窗口放进 windows")
	}
	return window, nil
}

func (c compiledSchedule) activeAt(t time.Time) bool {
	if c.hasFrom && t.Before(c.from) {
		return false
	}
	if c.hasUntil && !t.Before(c.until) {
		return false
	}
	if !c.top.Contains(t) {
		return false
	}
	if len(c.windows) == 0 {
		return true
	}
	for _, w := range c.windows {
		if w.Contains(t) {
			return true
		}
	}
	return false
}

func (c compiledSchedule) activeThrough(now time.Time) bool {
	for _, at := range openrouter.GraceSamples(now, c.grace) {
		if !c.activeAt(at) {
			return false
		}
	}
	return true
}

func (c compiledSchedule) boundaries(after, until time.Time) []time.Time {
	var out []time.Time
	for _, edge := range []struct {
		set bool
		at  time.Time
	}{{c.hasFrom, c.from}, {c.hasUntil, c.until}} {
		if edge.set && edge.at.After(after) && !edge.at.After(until) {
			out = append(out, edge.at)
		}
	}
	out = append(out, c.top.Boundaries(after, until)...)
	for _, w := range c.windows {
		out = append(out, w.Boundaries(after, until)...)
	}
	return out
}
