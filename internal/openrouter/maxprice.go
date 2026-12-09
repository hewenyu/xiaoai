package openrouter

import "math"

type PriceMode string

const (
	PriceModeStrict  PriceMode = "strict"
	PriceModeBlended PriceMode = "blended"

	BlendedPromptWeight = 4

	blendedItemCapFactor = 1.4
	priceEpsilon         = 1e-12
)

type RedLine struct {
	PriceMode            PriceMode
	BaselinePrompt1M     float64
	BaselineCompletion1M float64
	MaxDiscountRatio     float64
	FeeMultiplier        float64
}

type MaxPrice struct {
	Prompt     float64 `json:"prompt"`
	Completion float64 `json:"completion"`
	Request    float64 `json:"request"`
}

type PriceVerdict struct {
	WithinRedLine         bool
	MaxPrice              MaxPrice
	RealPrompt1M          float64
	RealCompletion1M      float64
	WeightedRealCost1M    float64
	WeightedDiscountRatio float64
}

func ComputeMaxPrice(line RedLine, bare BarePrice) PriceVerdict {
	if !allFinitePositive(
		line.BaselinePrompt1M, line.BaselineCompletion1M, line.MaxDiscountRatio, line.FeeMultiplier,
		bare.Prompt1M, bare.Completion1M,
	) {
		return PriceVerdict{}
	}
	p0, c0 := bare.Prompt1M, bare.Completion1M
	verdict := PriceVerdict{
		RealPrompt1M:     p0 * line.FeeMultiplier,
		RealCompletion1M: c0 * line.FeeMultiplier,
	}
	verdict.WeightedRealCost1M = BlendedPromptWeight*verdict.RealPrompt1M + verdict.RealCompletion1M
	verdict.WeightedDiscountRatio = verdict.WeightedRealCost1M /
		(BlendedPromptWeight*line.BaselinePrompt1M + line.BaselineCompletion1M)

	kIn := line.BaselinePrompt1M * line.MaxDiscountRatio / line.FeeMultiplier
	kOut := line.BaselineCompletion1M * line.MaxDiscountRatio / line.FeeMultiplier
	budget := BlendedPromptWeight*kIn + kOut
	if !allFinitePositive(kIn, kOut, budget, verdict.WeightedRealCost1M, verdict.WeightedDiscountRatio) {
		return PriceVerdict{}
	}

	var maxPrompt, maxCompletion float64
	switch line.PriceMode {
	case PriceModeStrict:
		if p0 > kIn+priceEpsilon || c0 > kOut+priceEpsilon {
			return verdict
		}
		maxPrompt, maxCompletion = kIn, kOut
	case PriceModeBlended:
		capIn, capOut := blendedItemCapFactor*kIn, blendedItemCapFactor*kOut
		if BlendedPromptWeight*p0+c0 > budget+priceEpsilon || p0 > capIn+priceEpsilon || c0 > capOut+priceEpsilon {
			return verdict
		}
		slack := math.Max(0, budget-BlendedPromptWeight*p0-c0)
		completionFirst := math.Min(capOut, c0+slack/2)
		maxPrompt = math.Min(capIn, (budget-completionFirst)/BlendedPromptWeight)
		maxCompletion = math.Min(capOut, budget-BlendedPromptWeight*maxPrompt)
	default:
		return verdict
	}
	maxPrompt, maxCompletion = math.Max(maxPrompt, p0), math.Max(maxCompletion, c0)
	if !allFinitePositive(maxPrompt, maxCompletion) {
		return PriceVerdict{}
	}
	verdict.WithinRedLine = true
	verdict.MaxPrice = MaxPrice{Prompt: maxPrompt, Completion: maxCompletion, Request: 0}
	return verdict
}

func allFinitePositive(values ...float64) bool {
	for _, v := range values {
		if !(v > 0 && !math.IsInf(v, 0) && !math.IsNaN(v)) {
			return false
		}
	}
	return true
}
