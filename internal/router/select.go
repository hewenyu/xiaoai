package router

import (
	"cmp"
	"errors"
	"slices"
	"time"
)

const (
	clusterWidth   = 1.05
	clusterEpsilon = 1e-12
)

var (
	ErrNoSnapshot       = errors.New("路由表尚未就绪")
	ErrUnknownModel     = errors.New("虚拟模型不存在")
	ErrGroupDisabled    = errors.New("路由组已停用")
	ErrGroupInvalid     = errors.New("路由组配置不合法")
	ErrProtocolMismatch = errors.New("路由组不支持该协议")
	ErrOutsideSchedule  = errors.New("路由组不在生效时间窗内")
	ErrNoCandidates     = errors.New("没有低于红线的可用端点")
)

type RouteRequest struct {
	Model               string
	Protocol            Protocol
	SessionID           string
	EstPromptTokens     int
	MaxOutputTokens     int
	HasTools            bool
	HasStructuredOutput bool
}

type Selection struct {
	GroupAlias          string
	FailoverTTFTMs      int
	CooldownSec         int
	MinThroughputP90TPS float64
	Candidates          []Candidate
}

func (r *Router) SelectCandidates(req RouteRequest) (Selection, error) {
	snap := r.snapshot.Load()
	if snap == nil {
		return Selection{}, ErrNoSnapshot
	}
	now := r.clock.Now()
	g, ok := snap.groups[req.Model]
	switch {
	case !ok:
		return Selection{}, ErrUnknownModel
	case g.configError != "":
		return Selection{}, ErrGroupInvalid
	case !g.config.Enabled:
		return Selection{}, ErrGroupDisabled
	case !g.config.Protocol.Serves(req.Protocol):
		return Selection{}, ErrProtocolMismatch
	case !g.schedule.activeThrough(now):
		return Selection{}, ErrOutsideSchedule
	}
	ladder := g.ladder(now, req, func(key EndpointKey) bool { return r.cooldowns.IsCoolingDown(key, now) })
	if len(ladder) == 0 {
		return Selection{}, ErrNoCandidates
	}
	if stuck, ok := r.sticky.Lookup(g.config.Alias, req.SessionID, now); ok {
		promote(ladder, stuck)
	}
	return Selection{
		GroupAlias:          g.config.Alias,
		FailoverTTFTMs:      g.config.FailoverTTFTMs,
		CooldownSec:         g.config.CooldownSec,
		MinThroughputP90TPS: g.config.Filters.MinThroughputP90TPS,
		Candidates:          ladder,
	}, nil
}

func (g *groupSnapshot) ladder(now time.Time, req RouteRequest, cooling func(EndpointKey) bool) []Candidate {
	var measured, unmeasured []Candidate
	for i := range g.candidates {
		if cooling(g.candidates[i].Key) {
			continue
		}
		c, ok := g.admitForRequest(now, req, &g.candidates[i])
		if !ok {
			continue
		}
		if c.HasCompleteTelemetry {
			measured = append(measured, c)
		} else {
			unmeasured = append(unmeasured, c)
		}
	}
	return append(clusterSort(measured), clusterSort(unmeasured)...)
}

func (g *groupSnapshot) admitForRequest(now time.Time, req RouteRequest, base *Candidate) (Candidate, bool) {
	promptTokens, outputTokens := max(req.EstPromptTokens, 0), max(req.MaxOutputTokens, 0)
	if outputTokens > 0 && base.MaxCompletionTokens != nil && outputTokens > *base.MaxCompletionTokens {
		return Candidate{}, false
	}
	if base.MaxPromptTokens != nil && promptTokens > *base.MaxPromptTokens {
		return Candidate{}, false
	}
	if base.ContextLength > 0 && (promptTokens > base.ContextLength || outputTokens > base.ContextLength-promptTokens) {
		return Candidate{}, false
	}
	if req.HasTools || req.HasStructuredOutput {
		if req.HasTools && !base.supportsTools {
			return Candidate{}, false
		}
		if req.HasStructuredOutput && !base.supportsStructured {
			return Candidate{}, false
		}
		if len(g.toolsQuants) > 0 {
			if _, ok := g.toolsQuants[base.Quantization]; !ok {
				return Candidate{}, false
			}
		}
	}
	c := *base
	if promptTokens > 0 && c.pricing.HasPromptTiers() {
		bare, rejection := c.pricing.Evaluate(now, g.schedule.grace, promptTokens)
		if rejection != nil || !c.applyPrice(g.redLine, bare) {
			return Candidate{}, false
		}
	}
	return c, true
}

func clusterSort(candidates []Candidate) []Candidate {
	slices.SortFunc(candidates, func(a, b Candidate) int {
		return cmp.Or(cmp.Compare(a.WeightedRealCost1M, b.WeightedRealCost1M), compareIdentity(a, b))
	})
	for start := 0; start < len(candidates); {
		limit := candidates[start].WeightedRealCost1M*clusterWidth + clusterEpsilon
		end := start + 1
		for end < len(candidates) && candidates[end].WeightedRealCost1M <= limit {
			end++
		}
		slices.SortFunc(candidates[start:end], compareWithinCluster)
		start = end
	}
	return candidates
}

func compareWithinCluster(a, b Candidate) int {
	return cmp.Or(
		cmp.Compare(b.quantRank, a.quantRank),
		cmp.Compare(b.Tier, a.Tier),
		cmp.Compare(throughputOf(b), throughputOf(a)),
		cmp.Compare(a.WeightedRealCost1M, b.WeightedRealCost1M),
		compareIdentity(a, b),
	)
}

func compareIdentity(a, b Candidate) int {
	return cmp.Or(
		compareStrings(a.ModelID, b.ModelID),
		compareStrings(a.ProviderTag, b.ProviderTag),
		compareStrings(a.Quantization, b.Quantization),
	)
}

func compareStrings(a, b string) int { return cmp.Compare(a, b) }

func throughputOf(c Candidate) float64 {
	if c.ThroughputP90 == nil {
		return -1
	}
	return *c.ThroughputP90
}

func promote(ladder []Candidate, key EndpointKey) {
	i := slices.IndexFunc(ladder, func(c Candidate) bool { return c.Key == key })
	if i <= 0 {
		return
	}
	stuck := ladder[i]
	copy(ladder[1:i+1], ladder[:i])
	ladder[0] = stuck
}
