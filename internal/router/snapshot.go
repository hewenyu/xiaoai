package router

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hewenyu/xiaoai/internal/openrouter"
)

const (
	ReasonBlockedProvider        = "blocked_provider"
	ReasonMissingProviderTag     = "missing_provider_tag"
	ReasonDuplicateEndpoint      = "duplicate_endpoint"
	ReasonContextTooSmall        = "context_too_small"
	ReasonQuantizationNotAllowed = "quantization_not_allowed"
	ReasonNullTelemetry          = "null_telemetry"
	ReasonUptimeBelowMin         = "uptime_below_min"
	ReasonLatencyAboveMax        = "latency_above_max"
	ReasonThroughputBelowMin     = "throughput_below_min"
	ReasonAboveRedLine           = "above_red_line"

	boundaryHorizon = 7 * 24 * time.Hour

	paramTools             = "tools"
	paramStructuredOutputs = "structured_outputs"
	paramResponseFormat    = "response_format"
)

type EndpointKey string

func NewEndpointKey(modelID, providerTag, quantization string) EndpointKey {
	return EndpointKey(modelID + "|" + providerTag + "|" + quantization)
}

type Candidate struct {
	Key                   EndpointKey
	ModelID               string
	Tier                  int
	ProviderTag           string
	ProviderName          string
	Quantization          string
	MaxPrice              openrouter.MaxPrice
	BarePrompt1M          float64
	BareCompletion1M      float64
	RealPrompt1M          float64
	RealCompletion1M      float64
	WeightedRealCost1M    float64
	WeightedDiscountRatio float64
	HasCompleteTelemetry  bool
	Uptime                *float64
	LatencyP90Ms          *float64
	ThroughputP90         *float64

	ContextLength       int
	MaxCompletionTokens *int
	MaxPromptTokens     *int

	pricing            openrouter.PriceTable
	quantRank          int
	supportsTools      bool
	supportsStructured bool
	hasHike            bool
	hikeAt             time.Time
}

type RejectedEndpoint struct {
	ModelID      string
	Tier         int
	ProviderTag  string
	ProviderName string
	Quantization string
	Reason       string
	Detail       string
}

type modelEndpoints struct {
	endpoints []openrouter.Endpoint
	fetchedAt time.Time
	err       string
}

type groupSnapshot struct {
	config        GroupConfig
	configError   string
	schedule      compiledSchedule
	redLine       openrouter.RedLine
	toolsQuants   map[string]struct{}
	candidates    []Candidate
	rejected      []RejectedEndpoint
	fetchErrors   []ModelFetchError
	wakeCandidate []time.Time
}

type ModelFetchError struct {
	ModelID string
	Error   string
}

type Snapshot struct {
	compiledAt time.Time
	global     GlobalConfig
	groups     map[string]*groupSnapshot
	aliases    []string
	nextWake   time.Time
	hasWake    bool
}

func (s *Snapshot) CompiledAt() time.Time { return s.compiledAt }

func compileSnapshot(now time.Time, global GlobalConfig, groups []GroupConfig, endpoints map[string]modelEndpoints) *Snapshot {
	snap := &Snapshot{
		compiledAt: now,
		global:     global,
		groups:     make(map[string]*groupSnapshot, len(groups)),
	}
	globalErr := global.Validate()
	var wake []time.Time
	for _, cfg := range groups {
		if _, dup := snap.groups[cfg.Alias]; dup {
			continue
		}
		g := compileGroup(now, global, globalErr, cfg, endpoints)
		snap.groups[cfg.Alias] = g
		snap.aliases = append(snap.aliases, cfg.Alias)
		wake = append(wake, g.wakeCandidate...)
	}
	slices.Sort(snap.aliases)
	snap.nextWake, snap.hasWake = earliestAfter(now, wake)
	return snap
}

func earliestAfter(now time.Time, candidates []time.Time) (time.Time, bool) {
	var earliest time.Time
	found := false
	for _, t := range candidates {
		if !t.After(now) {
			continue
		}
		if !found || t.Before(earliest) {
			earliest, found = t, true
		}
	}
	return earliest, found
}

func compileGroup(now time.Time, global GlobalConfig, globalErr error, cfg GroupConfig, endpoints map[string]modelEndpoints) *groupSnapshot {
	g := &groupSnapshot{config: cfg}
	if err := cfg.Validate(); err != nil {
		g.configError = err.Error()
		return g
	}
	if globalErr != nil {
		g.configError = globalErr.Error()
		return g
	}
	g.schedule, _ = cfg.Schedule.compile()
	if !cfg.Enabled {
		return g
	}
	g.redLine = openrouter.RedLine{
		PriceMode:            cfg.PriceMode,
		BaselinePrompt1M:     cfg.BaselinePrompt1M,
		BaselineCompletion1M: cfg.BaselineCompletion1M,
		MaxDiscountRatio:     cfg.MaxDiscountRatio,
		FeeMultiplier:        global.FeeMultiplier,
	}
	allowedQuants := quantSet(cfg.Filters.AllowedQuantizations)
	g.toolsQuants = quantSet(cfg.Filters.ToolsQuantizations)
	if len(g.toolsQuants) == 0 {
		g.toolsQuants = allowedQuants
	}
	blocked := make(map[string]struct{}, len(cfg.BlockedProviders))
	for _, slug := range cfg.BlockedProviders {
		blocked[strings.ToLower(strings.TrimSpace(slug))] = struct{}{}
	}

	grace := g.schedule.grace
	horizon := now.Add(boundaryHorizon)
	boundaries := g.schedule.boundaries(now, horizon)
	seen := make(map[EndpointKey]struct{})
	for _, model := range cfg.Models {
		cached := endpoints[model.ModelID]
		if cached.err != "" {
			g.fetchErrors = append(g.fetchErrors, ModelFetchError{ModelID: model.ModelID, Error: cached.err})
		}
		for i := range cached.endpoints {
			ep := &cached.endpoints[i]
			var candidate Candidate
			table, rejection := openrouter.CompilePricing(*ep)
			if rejection == nil {
				boundaries = append(boundaries, table.Boundaries(now, horizon)...)
				candidate, rejection = admit(now, global, g, allowedQuants, blocked, model, ep, table)
			}
			if rejection == nil {
				if _, dup := seen[candidate.Key]; dup {
					rejection = &openrouter.Rejection{Reason: ReasonDuplicateEndpoint, Detail: string(candidate.Key)}
				}
			}
			if rejection != nil {
				g.rejected = append(g.rejected, RejectedEndpoint{
					ModelID:      model.ModelID,
					Tier:         model.Tier,
					ProviderTag:  ep.Tag,
					ProviderName: ep.ProviderName,
					Quantization: openrouter.NormalizeQuantization(ep.Quantization),
					Reason:       rejection.Reason,
					Detail:       rejection.Detail,
				})
				continue
			}
			seen[candidate.Key] = struct{}{}
			g.candidates = append(g.candidates, candidate)
		}
	}
	for _, boundary := range boundaries {
		g.wakeCandidate = append(g.wakeCandidate, boundary.Add(-grace), boundary)
	}
	return g
}

func admit(now time.Time, global GlobalConfig, g *groupSnapshot, allowedQuants, blocked map[string]struct{}, model ModelCandidate, ep *openrouter.Endpoint, table openrouter.PriceTable) (Candidate, *openrouter.Rejection) {
	reject := func(reason, format string, args ...any) (Candidate, *openrouter.Rejection) {
		return Candidate{}, &openrouter.Rejection{Reason: reason, Detail: fmt.Sprintf(format, args...)}
	}
	if strings.TrimSpace(ep.Tag) == "" {
		return reject(ReasonMissingProviderTag, "端点没有 tag，无法用 provider.only 锁定")
	}
	if slug, hit := blockedBy(blocked, ep); hit {
		return reject(ReasonBlockedProvider, "命中黑名单 %s", slug)
	}
	grace := g.schedule.grace
	bare, rejection := table.Evaluate(now, grace, 0)
	if rejection != nil {
		return Candidate{}, rejection
	}
	filters := g.config.Filters
	if ep.ContextLength < filters.MinContextLength {
		return reject(ReasonContextTooSmall, "context_length=%d，要求不小于 %d", ep.ContextLength, filters.MinContextLength)
	}
	quant := openrouter.NormalizeQuantization(ep.Quantization)
	if len(allowedQuants) > 0 {
		if _, ok := allowedQuants[quant]; !ok {
			return reject(ReasonQuantizationNotAllowed, "量化精度 %s 不在白名单内", quant)
		}
	}
	c := Candidate{
		Key:          NewEndpointKey(model.ModelID, ep.Tag, quant),
		ModelID:      model.ModelID,
		Tier:         model.Tier,
		ProviderTag:  ep.Tag,
		ProviderName: ep.ProviderName,
		Quantization: quant,
		Uptime:       ep.UptimeLast30m,

		ContextLength:       ep.ContextLength,
		MaxCompletionTokens: ep.MaxCompletionTokens,
		MaxPromptTokens:     ep.MaxPromptTokens,

		pricing:   table,
		quantRank: quantRank(quant),
	}
	if latency, ok := ep.LatencyP90Ms(); ok {
		c.LatencyP90Ms = &latency
	}
	if ep.ThroughputLast30m != nil {
		throughput := ep.ThroughputLast30m.P90
		c.ThroughputP90 = &throughput
	}
	c.HasCompleteTelemetry = c.Uptime != nil && c.LatencyP90Ms != nil && c.ThroughputP90 != nil
	if !c.HasCompleteTelemetry && !global.AllowNullTelemetry {
		return reject(ReasonNullTelemetry, "uptime、latency、throughput 的 30 分钟测速不完整")
	}
	if c.Uptime != nil && *c.Uptime < filters.MinUptime {
		return reject(ReasonUptimeBelowMin, "uptime=%g，要求不低于 %g", *c.Uptime, filters.MinUptime)
	}
	if c.LatencyP90Ms != nil && filters.MaxTTFTP90Ms > 0 && *c.LatencyP90Ms > filters.MaxTTFTP90Ms {
		return reject(ReasonLatencyAboveMax, "latency p90=%gms，要求不高于 %gms", *c.LatencyP90Ms, filters.MaxTTFTP90Ms)
	}
	if c.ThroughputP90 != nil && filters.MinThroughputP90TPS > 0 && *c.ThroughputP90 < filters.MinThroughputP90TPS {
		return reject(ReasonThroughputBelowMin, "throughput p90=%g，要求不低于 %g", *c.ThroughputP90, filters.MinThroughputP90TPS)
	}
	if !c.applyPrice(g.redLine, bare) {
		return reject(ReasonAboveRedLine, "裸价 prompt=%g completion=%g USD/1M，含费加权折数 %.4f，红线 %g（%s）",
			bare.Prompt1M, bare.Completion1M, c.WeightedDiscountRatio, g.config.MaxDiscountRatio, g.config.PriceMode)
	}
	for _, param := range ep.SupportedParameters {
		switch param {
		case paramTools:
			c.supportsTools = true
		case paramStructuredOutputs, paramResponseFormat:
			c.supportsStructured = true
		}
	}
	c.hikeAt, c.hasHike = table.NextHike(now, grace, boundaryHorizon)
	return c, nil
}

func (c *Candidate) applyPrice(line openrouter.RedLine, bare openrouter.BarePrice) bool {
	verdict := openrouter.ComputeMaxPrice(line, bare)
	c.BarePrompt1M, c.BareCompletion1M = bare.Prompt1M, bare.Completion1M
	c.RealPrompt1M, c.RealCompletion1M = verdict.RealPrompt1M, verdict.RealCompletion1M
	c.WeightedRealCost1M = verdict.WeightedRealCost1M
	c.WeightedDiscountRatio = verdict.WeightedDiscountRatio
	c.MaxPrice = verdict.MaxPrice
	return verdict.WithinRedLine
}

func blockedBy(blocked map[string]struct{}, ep *openrouter.Endpoint) (string, bool) {
	tag := strings.ToLower(strings.TrimSpace(ep.Tag))
	base, _, _ := strings.Cut(tag, "/")
	for _, slug := range []string{tag, base, strings.ToLower(strings.TrimSpace(ep.ProviderName))} {
		if slug == "" {
			continue
		}
		if _, hit := blocked[slug]; hit {
			return slug, true
		}
	}
	return "", false
}

func quantSet(quants []string) map[string]struct{} {
	set := make(map[string]struct{}, len(quants))
	for _, q := range quants {
		set[openrouter.NormalizeQuantization(q)] = struct{}{}
	}
	return set
}

func quantRank(quant string) int {
	switch quant {
	case "fp32":
		return 6
	case "bf16", "fp16", openrouter.QuantizationUnknown:
		return 5
	case "mxfp8", "fp8":
		return 4
	case "int8", "fp6":
		return 3
	case "nvfp4", "mxfp4", "fp4":
		return 2
	case "int4":
		return 1
	default:
		return 0
	}
}
