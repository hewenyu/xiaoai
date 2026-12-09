package openrouter

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	QuantizationUnknown = "unknown"

	latencyUnitRatio = 500
)

type Price string

func (p *Price) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if bytes.Equal(data, []byte("null")) {
		*p = ""
		return nil
	}
	if len(data) > 0 && data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*p = Price(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(data, &n); err != nil {
		return fmt.Errorf("价格字段不是字符串或数字: %s", data)
	}
	*p = Price(n.String())
	return nil
}

func (p Price) parse() (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(string(p)), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

type PercentileStats struct {
	P50 float64 `json:"p50"`
	P75 float64 `json:"p75"`
	P90 float64 `json:"p90"`
	P99 float64 `json:"p99"`
}

type WorkloadPerf struct {
	Latency    *PercentileStats `json:"latency"`
	Throughput *PercentileStats `json:"throughput"`
}

type PerfByWorkload struct {
	TextGeneration *WorkloadPerf `json:"text_generation"`
}

type PricingOverride struct {
	Prompt            *Price   `json:"prompt"`
	Completion        *Price   `json:"completion"`
	Request           *Price   `json:"request"`
	InternalReasoning *Price   `json:"internal_reasoning"`
	MinPromptTokens   *float64 `json:"min_prompt_tokens"`
	UTCStart          *int     `json:"utc_start"`
	UTCEnd            *int     `json:"utc_end"`
	UTCDays           []string `json:"utc_days"`
}

type Pricing struct {
	Prompt            Price             `json:"prompt"`
	Completion        Price             `json:"completion"`
	Request           Price             `json:"request"`
	InternalReasoning Price             `json:"internal_reasoning"`
	Discount          Price             `json:"discount"`
	Overrides         []PricingOverride `json:"overrides"`
}

type Endpoint struct {
	Name                  string           `json:"name"`
	ModelID               string           `json:"model_id"`
	ProviderName          string           `json:"provider_name"`
	Tag                   string           `json:"tag"`
	Quantization          string           `json:"quantization"`
	ContextLength         int              `json:"context_length"`
	MaxCompletionTokens   *int             `json:"max_completion_tokens"`
	MaxPromptTokens       *int             `json:"max_prompt_tokens"`
	SupportedParameters   []string         `json:"supported_parameters"`
	Status                int              `json:"status"`
	UptimeLast30m         *float64         `json:"uptime_last_30m"`
	LatencyLast30m        *PercentileStats `json:"latency_last_30m"`
	ThroughputLast30m     *PercentileStats `json:"throughput_last_30m"`
	PerfLast30mByWorkload *PerfByWorkload  `json:"perf_last_30m_by_workload"`
	Pricing               Pricing          `json:"pricing"`
}

func NormalizeQuantization(q string) string {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return QuantizationUnknown
	}
	return q
}

func (e Endpoint) LatencyP90Ms() (float64, bool) {
	if e.LatencyLast30m == nil {
		return 0, false
	}
	p90 := e.LatencyLast30m.P90
	if perf := e.PerfLast30mByWorkload; perf != nil && perf.TextGeneration != nil && perf.TextGeneration.Latency != nil {
		if workloadP90 := perf.TextGeneration.Latency.P90; workloadP90 >= p90*latencyUnitRatio {
			return workloadP90, true
		}
	}
	return p90, true
}
