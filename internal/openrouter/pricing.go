package openrouter

import (
	"fmt"
	"math"
	"time"
)

const (
	ReasonEndpointStatusDown  = "endpoint_status_down"
	ReasonFreeDiscountTrap    = "free_discount_trap"
	ReasonNonzeroRequestFee   = "nonzero_request_fee"
	ReasonZeroOrNegativePrice = "zero_or_negative_price"
	ReasonInvalidPricing      = "invalid_pricing"

	tokensPerMillion = 1_000_000
)

type Rejection struct {
	Reason string
	Detail string
}

type BarePrice struct {
	Prompt1M     float64
	Completion1M float64
}

type tokenPrices struct {
	prompt, completion, reasoning, request float64
}

type compiledOverride struct {
	prompt, completion, reasoning, request *float64
	minPromptTokens                        *float64
	window                                 UTCWindow
}

type PriceTable struct {
	base      tokenPrices
	overrides []compiledOverride
}

func EvaluatePricing(ep Endpoint, now time.Time, grace time.Duration, promptTokens int) (BarePrice, *Rejection) {
	table, rejection := CompilePricing(ep)
	if rejection != nil {
		return BarePrice{}, rejection
	}
	return table.Evaluate(now, grace, promptTokens)
}

func (t PriceTable) Evaluate(now time.Time, grace time.Duration, promptTokens int) (BarePrice, *Rejection) {
	var worst BarePrice
	for _, at := range GraceSamples(now, grace) {
		price, rejection := t.bareAt(at, promptTokens)
		if rejection != nil {
			return BarePrice{}, rejection
		}
		worst.Prompt1M = math.Max(worst.Prompt1M, price.Prompt1M)
		worst.Completion1M = math.Max(worst.Completion1M, price.Completion1M)
	}
	return worst, nil
}

func (t PriceTable) HasPromptTiers() bool {
	for _, o := range t.overrides {
		if o.minPromptTokens != nil {
			return true
		}
	}
	return false
}

func (t PriceTable) Boundaries(after, until time.Time) []time.Time {
	var out []time.Time
	for _, o := range t.overrides {
		out = append(out, o.window.Boundaries(after, until)...)
	}
	return sortedUnique(out)
}

func (t PriceTable) NextHike(now time.Time, grace, horizon time.Duration) (time.Time, bool) {
	for _, boundary := range t.Boundaries(now.Add(grace), now.Add(horizon)) {
		before, rejectedBefore := t.bareAt(boundary.Add(-time.Minute), 0)
		if rejectedBefore != nil {
			continue
		}
		after, rejectedAfter := t.bareAt(boundary, 0)
		if rejectedAfter != nil || after.Prompt1M > before.Prompt1M || after.Completion1M > before.Completion1M {
			return boundary, true
		}
	}
	return time.Time{}, false
}

func ClosingInSec(hikeAt, now time.Time, grace time.Duration) int {
	remaining := hikeAt.Add(-grace).Sub(now)
	if remaining <= 0 {
		return 0
	}
	return int(math.Ceil(remaining.Seconds()))
}

func CompilePricing(ep Endpoint) (PriceTable, *Rejection) {
	if ep.Status != 0 {
		return PriceTable{}, &Rejection{ReasonEndpointStatusDown, fmt.Sprintf("status=%d", ep.Status)}
	}
	p := ep.Pricing
	if p.Discount != "" {
		discount, ok := p.Discount.parse()
		if !ok {
			return PriceTable{}, invalidPricing("discount", p.Discount)
		}
		if discount >= 1 {
			return PriceTable{}, &Rejection{ReasonFreeDiscountTrap, fmt.Sprintf("discount=%s", p.Discount)}
		}
	}
	if p.Request != "" {
		request, ok := p.Request.parse()
		if !ok || request != 0 {
			return PriceTable{}, &Rejection{ReasonNonzeroRequestFee, fmt.Sprintf("request=%s", p.Request)}
		}
	}
	var table PriceTable
	var ok bool
	if table.base.prompt, ok = p.Prompt.parse(); !ok {
		return PriceTable{}, unparseablePrice("prompt", p.Prompt)
	}
	if table.base.completion, ok = p.Completion.parse(); !ok {
		return PriceTable{}, unparseablePrice("completion", p.Completion)
	}
	if p.InternalReasoning != "" {
		if table.base.reasoning, ok = p.InternalReasoning.parse(); !ok {
			return PriceTable{}, unparseablePrice("internal_reasoning", p.InternalReasoning)
		}
	}
	for i, o := range p.Overrides {
		compiled, rejection := compileOverride(i, o)
		if rejection != nil {
			return PriceTable{}, rejection
		}
		table.overrides = append(table.overrides, compiled)
	}
	return table, nil
}

func compileOverride(index int, o PricingOverride) (compiledOverride, *Rejection) {
	var out compiledOverride
	fields := []struct {
		name string
		raw  *Price
		dst  **float64
	}{
		{"prompt", o.Prompt, &out.prompt},
		{"completion", o.Completion, &out.completion},
		{"internal_reasoning", o.InternalReasoning, &out.reasoning},
		{"request", o.Request, &out.request},
	}
	for _, f := range fields {
		if f.raw == nil {
			continue
		}
		value, ok := f.raw.parse()
		if !ok {
			if f.name == "request" {
				return compiledOverride{}, &Rejection{ReasonNonzeroRequestFee, fmt.Sprintf("overrides[%d].request=%s", index, *f.raw)}
			}
			return compiledOverride{}, unparseablePrice(fmt.Sprintf("overrides[%d].%s", index, f.name), *f.raw)
		}
		*f.dst = &value
	}
	if o.MinPromptTokens != nil {
		if math.IsNaN(*o.MinPromptTokens) || math.IsInf(*o.MinPromptTokens, 0) {
			return compiledOverride{}, &Rejection{ReasonInvalidPricing, fmt.Sprintf("overrides[%d].min_prompt_tokens 不是有限数", index)}
		}
		threshold := *o.MinPromptTokens
		out.minPromptTokens = &threshold
	}
	window, err := NewUTCWindow(o.UTCDays, o.UTCStart, o.UTCEnd)
	if err != nil {
		return compiledOverride{}, &Rejection{ReasonInvalidPricing, fmt.Sprintf("overrides[%d]: %v", index, err)}
	}
	out.window = window
	return out, nil
}

func invalidPricing(field string, raw Price) *Rejection {
	return &Rejection{ReasonInvalidPricing, fmt.Sprintf("%s=%q 无法解析", field, string(raw))}
}

func unparseablePrice(field string, raw Price) *Rejection {
	return &Rejection{ReasonZeroOrNegativePrice, fmt.Sprintf("%s=%q 不是有限的正数单价", field, string(raw))}
}

func (o compiledOverride) matches(at time.Time, promptTokens int) bool {
	if o.minPromptTokens != nil && float64(promptTokens) <= *o.minPromptTokens {
		return false
	}
	return o.window.Contains(at)
}

func (t PriceTable) effectiveAt(at time.Time, promptTokens int) tokenPrices {
	prices := t.base
	for _, o := range t.overrides {
		if !o.matches(at, promptTokens) {
			continue
		}
		if o.prompt != nil {
			prices.prompt = *o.prompt
		}
		if o.completion != nil {
			prices.completion = *o.completion
		}
		if o.reasoning != nil {
			prices.reasoning = *o.reasoning
		}
		if o.request != nil {
			prices.request = *o.request
		}
	}
	return prices
}

func (t PriceTable) bareAt(at time.Time, promptTokens int) (BarePrice, *Rejection) {
	prices := t.effectiveAt(at, promptTokens)
	if prices.request != 0 {
		return BarePrice{}, &Rejection{ReasonNonzeroRequestFee, fmt.Sprintf("%s 生效的 request=%g", at.UTC().Format(time.RFC3339), prices.request)}
	}
	if prices.prompt <= 0 || prices.completion <= 0 {
		return BarePrice{}, &Rejection{ReasonZeroOrNegativePrice, fmt.Sprintf("%s 生效的 prompt=%g completion=%g", at.UTC().Format(time.RFC3339), prices.prompt, prices.completion)}
	}
	completion := prices.completion
	if prices.reasoning > 0 {
		completion = math.Max(completion, prices.reasoning)
	}
	bare := BarePrice{Prompt1M: prices.prompt * tokensPerMillion, Completion1M: completion * tokensPerMillion}
	if math.IsInf(bare.Prompt1M, 0) || math.IsInf(bare.Completion1M, 0) {
		return BarePrice{}, &Rejection{ReasonZeroOrNegativePrice, "单价乘 1e6 后溢出"}
	}
	return bare, nil
}
