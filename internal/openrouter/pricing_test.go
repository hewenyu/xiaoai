package openrouter

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
	"time"
)

const grace = 15 * time.Second

func intp(v int) *int                 { return &v }
func floatp(v float64) *float64       { return &v }
func pricep(v string) *Price          { p := Price(v); return &p }
func utc(s string) time.Time          { t, _ := time.Parse(time.RFC3339, s); return t }
func near(a, b float64) bool          { return math.Abs(a-b) <= 1e-9*math.Max(1, math.Abs(b)) }
func basePricing() Pricing            { return Pricing{Prompt: "0.000001", Completion: "0.000002"} }
func endpointWith(p Pricing) Endpoint { return Endpoint{Tag: "acme/fp8", Pricing: p} }

func TestUTCHelperParses(t *testing.T) {
	if got := utc("2026-12-07T16:30:00Z"); got.Weekday() != time.Monday || got.Hour() != 16 {
		t.Fatalf("utc 辅助函数解析出 %v", got)
	}
}

func TestEvaluatePricingRejectsTraps(t *testing.T) {
	now := utc("2026-12-07T12:00:00Z")
	cases := []struct {
		name   string
		mutate func(*Endpoint)
		reason string
	}{
		{"status 非 0", func(e *Endpoint) { e.Status = -2 }, ReasonEndpointStatusDown},
		{"status 为正也剔除", func(e *Endpoint) { e.Status = 1 }, ReasonEndpointStatusDown},
		{"discount 等于 1", func(e *Endpoint) { e.Pricing.Discount = "1" }, ReasonFreeDiscountTrap},
		{"discount 大于 1", func(e *Endpoint) { e.Pricing.Discount = "1.2" }, ReasonFreeDiscountTrap},
		{"discount 无法解析", func(e *Endpoint) { e.Pricing.Discount = "half" }, ReasonInvalidPricing},
		{"按次收费", func(e *Endpoint) { e.Pricing.Request = "0.001" }, ReasonNonzeroRequestFee},
		{"request 无法解析", func(e *Endpoint) { e.Pricing.Request = "free" }, ReasonNonzeroRequestFee},
		{"输入 $0 陷阱", func(e *Endpoint) { e.Pricing.Prompt = "0" }, ReasonZeroOrNegativePrice},
		{"输出 $0 陷阱", func(e *Endpoint) { e.Pricing.Completion = "0" }, ReasonZeroOrNegativePrice},
		{"输入为负", func(e *Endpoint) { e.Pricing.Prompt = "-0.000001" }, ReasonZeroOrNegativePrice},
		{"输入缺失", func(e *Endpoint) { e.Pricing.Prompt = "" }, ReasonZeroOrNegativePrice},
		{"输出是 NaN", func(e *Endpoint) { e.Pricing.Completion = "NaN" }, ReasonZeroOrNegativePrice},
		{"输出是 Inf", func(e *Endpoint) { e.Pricing.Completion = "+Inf" }, ReasonZeroOrNegativePrice},
		{"override 把输入改成 0", func(e *Endpoint) {
			e.Pricing.Overrides = []PricingOverride{{Prompt: pricep("0")}}
		}, ReasonZeroOrNegativePrice},
		{"override 生效时按次收费", func(e *Endpoint) {
			e.Pricing.Overrides = []PricingOverride{{Request: pricep("0.01")}}
		}, ReasonNonzeroRequestFee},
		{"override 的星期无法识别", func(e *Endpoint) {
			e.Pricing.Overrides = []PricingOverride{{Prompt: pricep("0.000002"), UTCDays: []string{"funday"}}}
		}, ReasonInvalidPricing},
		{"override 的 utc_start 越界", func(e *Endpoint) {
			e.Pricing.Overrides = []PricingOverride{{Prompt: pricep("0.000002"), UTCStart: intp(2460)}}
		}, ReasonInvalidPricing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ep := endpointWith(basePricing())
			tc.mutate(&ep)
			price, rejection := EvaluatePricing(ep, now, grace, 0)
			if rejection == nil {
				t.Fatalf("端点没有被剔除，得到价格 %+v", price)
			}
			if rejection.Reason != tc.reason {
				t.Errorf("剔除原因 = %q（%s），期望 %q", rejection.Reason, rejection.Detail, tc.reason)
			}
		})
	}
}

func TestEvaluatePricingAcceptsZeroRequestFee(t *testing.T) {
	p := basePricing()
	p.Request = "0"
	price, rejection := EvaluatePricing(endpointWith(p), utc("2026-12-07T12:00:00Z"), grace, 0)
	if rejection != nil {
		t.Fatalf("request=0 的端点被剔除: %+v", rejection)
	}
	if !near(price.Prompt1M, 1) || !near(price.Completion1M, 2) {
		t.Errorf("裸价 = %+v，期望 prompt=1 completion=2", price)
	}
}

func TestEvaluatePricingUsesReasoningPriceWhenHigher(t *testing.T) {
	now := utc("2026-12-07T12:00:00Z")
	cases := []struct {
		name           string
		reasoning      Price
		wantCompletion float64
	}{
		{"internal_reasoning 高于 completion", "0.000005", 5},
		{"internal_reasoning 低于 completion", "0.000001", 2},
		{"internal_reasoning 为 0", "0", 2},
		{"internal_reasoning 缺省", "", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := basePricing()
			p.InternalReasoning = tc.reasoning
			price, rejection := EvaluatePricing(endpointWith(p), now, grace, 0)
			if rejection != nil {
				t.Fatalf("被剔除: %+v", rejection)
			}
			if !near(price.Completion1M, tc.wantCompletion) {
				t.Errorf("Completion1M = %v，期望 %v", price.Completion1M, tc.wantCompletion)
			}
			if !near(price.Prompt1M, 1) {
				t.Errorf("Prompt1M = %v，期望 1", price.Prompt1M)
			}
		})
	}
}

func TestEvaluatePricingDoesNotApplyDiscountTwice(t *testing.T) {
	p := basePricing()
	p.Discount = "0.5"
	price, rejection := EvaluatePricing(endpointWith(p), utc("2026-12-07T12:00:00Z"), grace, 0)
	if rejection != nil {
		t.Fatalf("被剔除: %+v", rejection)
	}
	if !near(price.Prompt1M, 1) || !near(price.Completion1M, 2) {
		t.Errorf("裸价 = %+v，期望 prompt=1 completion=2（不再乘 1-discount）", price)
	}
}

func promptAt(t *testing.T, ep Endpoint, at string, promptTokens int) float64 {
	t.Helper()
	price, rejection := EvaluatePricing(ep, utc(at), 0, promptTokens)
	if rejection != nil {
		t.Fatalf("%s 被剔除: %+v", at, rejection)
	}
	return price.Prompt1M
}

func TestOverrideWindows(t *testing.T) {
	const base, peak = 1.0, 3.0
	override := func(days []string, start, end *int) Endpoint {
		p := basePricing()
		p.Overrides = []PricingOverride{{Prompt: pricep("0.000003"), UTCDays: days, UTCStart: start, UTCEnd: end}}
		return endpointWith(p)
	}
	cases := []struct {
		name string
		ep   Endpoint
		at   string
		want float64
	}{
		{"只有 utc_days：周六零点生效", override([]string{"saturday", "sunday"}, nil, nil), "2026-12-12T00:00:00Z", peak},
		{"只有 utc_days：周日 23:59 生效", override([]string{"saturday", "sunday"}, nil, nil), "2026-12-13T23:59:59Z", peak},
		{"只有 utc_days：周五不生效", override([]string{"saturday", "sunday"}, nil, nil), "2026-12-11T23:59:59Z", base},
		{"只有 utc_days：周一不生效", override([]string{"saturday", "sunday"}, nil, nil), "2026-12-14T00:00:00Z", base},
		{"utc_days 缩写且大小写混用", override([]string{"Sat", "SUN"}, nil, nil), "2026-12-12T12:00:00Z", peak},
		{"没有 utc_days：周三生效", override(nil, intp(900), intp(1700)), "2026-12-09T09:00:00Z", peak},
		{"没有 utc_days：周日生效", override(nil, intp(900), intp(1700)), "2026-12-13T16:59:00Z", peak},
		{"终点不含", override(nil, intp(900), intp(1700)), "2026-12-09T17:00:00Z", base},
		{"起点之前", override(nil, intp(900), intp(1700)), "2026-12-09T08:59:59Z", base},
		{"utc_end 为 0：23:59 生效", override(nil, intp(2200), intp(0)), "2026-12-09T23:59:00Z", peak},
		{"utc_end 为 0：22:00 生效", override(nil, intp(2200), intp(0)), "2026-12-09T22:00:00Z", peak},
		{"utc_end 为 0：21:59 不生效", override(nil, intp(2200), intp(0)), "2026-12-09T21:59:00Z", base},
		{"utc_end 为 0：次日 00:00 不生效", override(nil, intp(2200), intp(0)), "2026-12-10T00:00:00Z", base},
		{"只有 utc_end：从零点起", override(nil, nil, intp(600)), "2026-12-09T05:59:00Z", peak},
		{"只有 utc_end：终点不含", override(nil, nil, intp(600)), "2026-12-09T06:00:00Z", base},
		{"只有 utc_start：到 24:00", override(nil, intp(1800), nil), "2026-12-09T23:59:00Z", peak},
		{"只有 utc_start：起点之前", override(nil, intp(1800), nil), "2026-12-09T17:59:00Z", base},
		{"1630..30：16:30 生效", override(nil, intp(1630), intp(30)), "2026-12-09T16:30:00Z", peak},
		{"1630..30：23:59 生效", override(nil, intp(1630), intp(30)), "2026-12-09T23:59:00Z", peak},
		{"1630..30：00:29 生效", override(nil, intp(1630), intp(30)), "2026-12-10T00:29:00Z", peak},
		{"1630..30：00:30 不生效", override(nil, intp(1630), intp(30)), "2026-12-10T00:30:00Z", base},
		{"1630..30：16:29 不生效", override(nil, intp(1630), intp(30)), "2026-12-09T16:29:00Z", base},
		{"1630..30：正午不生效", override(nil, intp(1630), intp(30)), "2026-12-09T12:00:00Z", base},
		{"start 等于 end 是空集", override(nil, intp(900), intp(900)), "2026-12-09T09:00:00Z", base},
		{"星期与时段取 AND：周六窗内", override([]string{"saturday"}, intp(900), intp(1700)), "2026-12-12T10:00:00Z", peak},
		{"星期与时段取 AND：周六窗外", override([]string{"saturday"}, intp(900), intp(1700)), "2026-12-12T18:00:00Z", base},
		{"星期与时段取 AND：周五窗内", override([]string{"saturday"}, intp(900), intp(1700)), "2026-12-11T10:00:00Z", base},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := promptAt(t, tc.ep, tc.at, 0); !near(got, tc.want) {
				t.Errorf("%s 的输入裸价 = %v，期望 %v", tc.at, got, tc.want)
			}
		})
	}
}

func TestOverridesUseUTCNotLocalZone(t *testing.T) {
	p := basePricing()
	p.Overrides = []PricingOverride{{Prompt: pricep("0.000003"), UTCStart: intp(900), UTCEnd: intp(1700)}}
	shanghai := time.FixedZone("UTC+8", 8*3600)
	at := time.Date(2026, 12, 9, 20, 0, 0, 0, shanghai)
	price, rejection := EvaluatePricing(endpointWith(p), at, 0, 0)
	if rejection != nil {
		t.Fatalf("被剔除: %+v", rejection)
	}
	if !near(price.Prompt1M, 3) {
		t.Errorf("本地 20:00（UTC 12:00）的输入裸价 = %v，期望窗内价 3", price.Prompt1M)
	}
}

func TestGraceBufferTakesPostWindowPrice(t *testing.T) {
	p := Pricing{Prompt: "0.000004", Completion: "0.000008"}
	p.Overrides = []PricingOverride{{
		Prompt: pricep("0.000001"), Completion: pricep("0.000002"),
		UTCStart: intp(1630), UTCEnd: intp(30),
	}}
	ep := endpointWith(p)
	cases := []struct {
		name                       string
		now                        string
		wantPrompt, wantCompletion float64
	}{
		{"距关窗 20 秒保持窗内低价", "2026-12-10T00:29:40Z", 1, 2},
		{"距关窗 16 秒保持窗内低价", "2026-12-10T00:29:44Z", 1, 2},
		{"距关窗 15 秒取关窗后高价", "2026-12-10T00:29:45Z", 4, 8},
		{"距关窗 10 秒取关窗后高价", "2026-12-10T00:29:50Z", 4, 8},
		{"关窗时刻是高价", "2026-12-10T00:30:00Z", 4, 8},
		{"开窗前 10 秒仍是高价", "2026-12-09T16:29:50Z", 4, 8},
		{"开窗后是低价", "2026-12-09T16:30:00Z", 1, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			price, rejection := EvaluatePricing(ep, utc(tc.now), grace, 0)
			if rejection != nil {
				t.Fatalf("被剔除: %+v", rejection)
			}
			if !near(price.Prompt1M, tc.wantPrompt) || !near(price.Completion1M, tc.wantCompletion) {
				t.Errorf("裸价 = %+v，期望 prompt=%v completion=%v", price, tc.wantPrompt, tc.wantCompletion)
			}
		})
	}
}

func TestGraceBufferTakesPerFieldMaximum(t *testing.T) {
	p := Pricing{Prompt: "0.000004", Completion: "0.000002"}
	p.Overrides = []PricingOverride{{
		Prompt: pricep("0.000001"), Completion: pricep("0.000009"), UTCEnd: intp(600),
	}}
	price, rejection := EvaluatePricing(endpointWith(p), utc("2026-12-09T05:59:50Z"), grace, 0)
	if rejection != nil {
		t.Fatalf("被剔除: %+v", rejection)
	}
	if !near(price.Prompt1M, 4) || !near(price.Completion1M, 9) {
		t.Errorf("裸价 = %+v，期望输入取窗外 4、输出取窗内 9", price)
	}
}

func TestGraceBufferRejectsWhenTrapStartsInsideBuffer(t *testing.T) {
	p := basePricing()
	p.Overrides = []PricingOverride{{Prompt: pricep("0"), UTCStart: intp(600), UTCEnd: intp(700)}}
	ep := endpointWith(p)
	if _, rejection := EvaluatePricing(ep, utc("2026-12-09T05:59:50Z"), grace, 0); rejection == nil || rejection.Reason != ReasonZeroOrNegativePrice {
		t.Errorf("距 $0 窗口 10 秒时应当剔除，得到 %+v", rejection)
	}
	if _, rejection := EvaluatePricing(ep, utc("2026-12-09T05:59:40Z"), grace, 0); rejection != nil {
		t.Errorf("距 $0 窗口 20 秒时不应剔除，得到 %+v", rejection)
	}
}

func TestMinPromptTokensTierIsStrictlyGreater(t *testing.T) {
	p := basePricing()
	p.Overrides = []PricingOverride{{
		Prompt: pricep("0.000002"), Completion: pricep("0.000006"), MinPromptTokens: floatp(200000),
	}}
	ep := endpointWith(p)
	cases := []struct {
		tokens                     int
		wantPrompt, wantCompletion float64
	}{
		{0, 1, 2},
		{199999, 1, 2},
		{200000, 1, 2},
		{200001, 2, 6},
		{900000, 2, 6},
	}
	for _, tc := range cases {
		price, rejection := EvaluatePricing(ep, utc("2026-12-09T12:00:00Z"), grace, tc.tokens)
		if rejection != nil {
			t.Fatalf("promptTokens=%d 被剔除: %+v", tc.tokens, rejection)
		}
		if !near(price.Prompt1M, tc.wantPrompt) || !near(price.Completion1M, tc.wantCompletion) {
			t.Errorf("promptTokens=%d 的裸价 = %+v，期望 prompt=%v completion=%v", tc.tokens, price, tc.wantPrompt, tc.wantCompletion)
		}
	}
	table, rejection := CompilePricing(ep)
	if rejection != nil || !table.HasPromptTiers() {
		t.Errorf("HasPromptTiers 应为 true（rejection=%+v）", rejection)
	}
	if plain, _ := CompilePricing(endpointWith(basePricing())); plain.HasPromptTiers() {
		t.Error("没有 min_prompt_tokens 的端点 HasPromptTiers 应为 false")
	}
}

func TestLaterOverridesReplaceOnlyTheirOwnFields(t *testing.T) {
	p := Pricing{Prompt: "0.000001", Completion: "0.000002", InternalReasoning: "0.000001"}
	p.Overrides = []PricingOverride{
		{Prompt: pricep("0.000003"), Completion: pricep("0.000004")},
		{Prompt: pricep("0.000005"), MinPromptTokens: floatp(1000)},
		{InternalReasoning: pricep("0.000007"), UTCDays: []string{"wednesday"}},
	}
	ep := endpointWith(p)
	cases := []struct {
		name                       string
		at                         string
		tokens                     int
		wantPrompt, wantCompletion float64
	}{
		{"只命中第一项", "2026-12-10T12:00:00Z", 0, 3, 4},
		{"第二项只覆盖输入，输出继承第一项", "2026-12-10T12:00:00Z", 5000, 5, 4},
		{"第三项只覆盖推理价，输入继承第二项", "2026-12-09T12:00:00Z", 5000, 5, 7},
		{"第三项命中、第二项不命中", "2026-12-09T12:00:00Z", 0, 3, 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			price, rejection := EvaluatePricing(ep, utc(tc.at), 0, tc.tokens)
			if rejection != nil {
				t.Fatalf("被剔除: %+v", rejection)
			}
			if !near(price.Prompt1M, tc.wantPrompt) || !near(price.Completion1M, tc.wantCompletion) {
				t.Errorf("裸价 = %+v，期望 prompt=%v completion=%v", price, tc.wantPrompt, tc.wantCompletion)
			}
		})
	}
}

func TestGraceSamples(t *testing.T) {
	cases := []struct {
		name  string
		now   string
		grace time.Duration
		want  []string
	}{
		{"不跨分钟", "2026-12-09T05:59:40Z", 15 * time.Second, []string{"2026-12-09T05:59:40Z", "2026-12-09T05:59:55Z"}},
		{"跨一个分钟整点", "2026-12-09T05:59:50Z", 15 * time.Second, []string{"2026-12-09T05:59:50Z", "2026-12-09T06:00:00Z", "2026-12-09T06:00:05Z"}},
		{"终点正好是整点", "2026-12-09T05:59:45Z", 15 * time.Second, []string{"2026-12-09T05:59:45Z", "2026-12-09T06:00:00Z"}},
		{"起点是整点", "2026-12-09T06:00:00Z", 90 * time.Second, []string{"2026-12-09T06:00:00Z", "2026-12-09T06:01:00Z", "2026-12-09T06:01:30Z"}},
		{"grace 为 0", "2026-12-09T06:00:07Z", 0, []string{"2026-12-09T06:00:07Z"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, at := range GraceSamples(utc(tc.now), tc.grace) {
				got = append(got, at.UTC().Format(time.RFC3339))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("GraceSamples = %v，期望 %v", got, tc.want)
			}
		})
	}
}

func formatTimes(times []time.Time) []string {
	out := make([]string, 0, len(times))
	for _, at := range times {
		out = append(out, at.UTC().Format(time.RFC3339))
	}
	return out
}

func TestPriceBoundaries(t *testing.T) {
	p := basePricing()
	p.Overrides = []PricingOverride{
		{Prompt: pricep("0.000003"), UTCStart: intp(1630), UTCEnd: intp(30)},
		{Prompt: pricep("0.000004"), UTCDays: []string{"saturday", "sunday"}},
		{Prompt: pricep("0.000005"), MinPromptTokens: floatp(1000)},
	}
	table, rejection := CompilePricing(endpointWith(p))
	if rejection != nil {
		t.Fatalf("被剔除: %+v", rejection)
	}
	after := utc("2026-12-11T00:30:00Z")
	got := formatTimes(table.Boundaries(after, after.Add(72*time.Hour)))
	want := []string{
		"2026-12-11T16:30:00Z",
		"2026-12-12T00:00:00Z",
		"2026-12-12T00:30:00Z",
		"2026-12-12T16:30:00Z",
		"2026-12-13T00:30:00Z",
		"2026-12-13T16:30:00Z",
		"2026-12-14T00:00:00Z",
		"2026-12-14T00:30:00Z",
	}
	if !slices.Equal(got, want) {
		t.Errorf("Boundaries =\n%v\n期望\n%v", got, want)
	}
}

func TestBoundariesAreStrictlyAfterStartAndSkipNonTransitions(t *testing.T) {
	cases := []struct {
		name       string
		days       []string
		start, end *int
		after      string
		hours      int
		want       []string
	}{
		{"起点落在边界上时不含该边界", nil, intp(900), intp(1700), "2026-12-09T09:00:00Z", 24,
			[]string{"2026-12-09T17:00:00Z", "2026-12-10T09:00:00Z"}},
		{"utc_end 为 0 的终点是次日零点", nil, intp(2200), intp(0), "2026-12-09T12:00:00Z", 24,
			[]string{"2026-12-09T22:00:00Z", "2026-12-10T00:00:00Z"}},
		{"全天全周没有边界", nil, nil, nil, "2026-12-09T12:00:00Z", 72, nil},
		{"0 到 2400 没有边界", nil, intp(0), intp(2400), "2026-12-09T12:00:00Z", 72, nil},
		{"空集窗口没有边界", nil, intp(900), intp(900), "2026-12-09T12:00:00Z", 72, nil},
		{"相邻两天连续生效时零点不算边界", []string{"saturday", "sunday"}, nil, nil, "2026-12-11T12:00:00Z", 96,
			[]string{"2026-12-12T00:00:00Z", "2026-12-14T00:00:00Z"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			window, err := NewUTCWindow(tc.days, tc.start, tc.end)
			if err != nil {
				t.Fatalf("NewUTCWindow: %v", err)
			}
			after := utc(tc.after)
			got := formatTimes(window.Boundaries(after, after.Add(time.Duration(tc.hours)*time.Hour)))
			if !slices.Equal(got, tc.want) {
				t.Errorf("Boundaries = %v，期望 %v", got, tc.want)
			}
		})
	}
}

func TestNextHikeAndClosingInSec(t *testing.T) {
	p := Pricing{Prompt: "0.000004", Completion: "0.000008"}
	p.Overrides = []PricingOverride{{
		Prompt: pricep("0.000001"), Completion: pricep("0.000002"),
		UTCStart: intp(1630), UTCEnd: intp(30),
	}}
	table, rejection := CompilePricing(endpointWith(p))
	if rejection != nil {
		t.Fatalf("被剔除: %+v", rejection)
	}
	week := 7 * 24 * time.Hour
	cases := []struct {
		name        string
		now         string
		wantHike    string
		wantClosing int
	}{
		{"窗内：下一次涨价是今晚关窗", "2026-12-09T20:00:00Z", "2026-12-10T00:30:00Z", 4*3600 + 30*60 - 15},
		{"窗外：跳过降价边界，取明晚关窗", "2026-12-09T12:00:00Z", "2026-12-10T00:30:00Z", 12*3600 + 30*60 - 15},
		{"已进入提前量：本次涨价已计入，取下一次", "2026-12-10T00:29:50Z", "2026-12-11T00:30:00Z", 24*3600 + 10 - 15},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := utc(tc.now)
			hike, ok := table.NextHike(now, grace, week)
			if !ok {
				t.Fatal("没有找到下一次涨价")
			}
			if got := hike.UTC().Format(time.RFC3339); got != tc.wantHike {
				t.Errorf("NextHike = %s，期望 %s", got, tc.wantHike)
			}
			if got := ClosingInSec(hike, now, grace); got != tc.wantClosing {
				t.Errorf("ClosingInSec = %d，期望 %d", got, tc.wantClosing)
			}
		})
	}

	flat, _ := CompilePricing(endpointWith(basePricing()))
	if hike, ok := flat.NextHike(utc("2026-12-09T12:00:00Z"), grace, week); ok {
		t.Errorf("没有 overrides 的端点不应有涨价时刻，得到 %v", hike)
	}
	if got := ClosingInSec(utc("2026-12-09T12:00:00Z"), utc("2026-12-09T12:00:00Z"), grace); got != 0 {
		t.Errorf("已过关窗提前量时 ClosingInSec = %d，期望 0", got)
	}
}

func TestComputeMaxPriceFeeMultiplierAndStrict(t *testing.T) {
	line := RedLine{
		PriceMode:            PriceModeStrict,
		BaselinePrompt1M:     10,
		BaselineCompletion1M: 30,
		MaxDiscountRatio:     0.5,
		FeeMultiplier:        1.055,
	}
	const kIn, kOut = 5 / 1.055, 15 / 1.055

	onLine := ComputeMaxPrice(line, BarePrice{Prompt1M: kIn, Completion1M: kOut})
	if !onLine.WithinRedLine {
		t.Fatal("裸价等于 K_in、K_out 的端点应当入池")
	}
	if !near(onLine.MaxPrice.Prompt, kIn) || !near(onLine.MaxPrice.Completion, kOut) || onLine.MaxPrice.Request != 0 {
		t.Errorf("strict 的 max_price = %+v，期望 prompt=%v completion=%v request=0", onLine.MaxPrice, kIn, kOut)
	}
	if !near(onLine.RealPrompt1M, 5) || !near(onLine.RealCompletion1M, 15) {
		t.Errorf("含费成本 = %v / %v，期望 5 / 15", onLine.RealPrompt1M, onLine.RealCompletion1M)
	}
	if !near(onLine.WeightedDiscountRatio, 0.5) {
		t.Errorf("加权折数 = %v，期望 0.5", onLine.WeightedDiscountRatio)
	}

	cheap := ComputeMaxPrice(line, BarePrice{Prompt1M: 2, Completion1M: 6})
	if !cheap.WithinRedLine || !near(cheap.MaxPrice.Prompt, kIn) || !near(cheap.MaxPrice.Completion, kOut) || cheap.MaxPrice.Request != 0 {
		t.Errorf("strict 对低价端点应当下发 K_in、K_out，得到 %+v", cheap)
	}
	if !near(cheap.RealPrompt1M, 2.11) || !near(cheap.RealCompletion1M, 6.33) {
		t.Errorf("含费成本 = %v / %v，期望 2.11 / 6.33", cheap.RealPrompt1M, cheap.RealCompletion1M)
	}
	if !near(cheap.WeightedRealCost1M, 4*2.11+6.33) {
		t.Errorf("加权含费成本 = %v，期望 %v", cheap.WeightedRealCost1M, 4*2.11+6.33)
	}
	if !near(cheap.WeightedDiscountRatio, (4*2.11+6.33)/70) {
		t.Errorf("加权折数 = %v，期望 %v", cheap.WeightedDiscountRatio, (4*2.11+6.33)/70)
	}

	rejected := []struct {
		name string
		bare BarePrice
	}{
		{"输入略高于 K_in", BarePrice{Prompt1M: kIn * 1.000001, Completion1M: kOut}},
		{"输出略高于 K_out", BarePrice{Prompt1M: kIn, Completion1M: kOut * 1.000001}},
		{"裸价等于不除手续费的红线", BarePrice{Prompt1M: 5, Completion1M: 6}},
		{"输入偏科：strict 不做加权", BarePrice{Prompt1M: 6, Completion1M: 1}},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			verdict := ComputeMaxPrice(line, tc.bare)
			if verdict.WithinRedLine {
				t.Errorf("裸价 %+v 不应入池", tc.bare)
			}
			if verdict.MaxPrice != (MaxPrice{}) {
				t.Errorf("超红线时不应给出 max_price，得到 %+v", verdict.MaxPrice)
			}
		})
	}
}

func TestComputeMaxPriceBlendedWaterFilling(t *testing.T) {
	line := RedLine{
		PriceMode:            PriceModeBlended,
		BaselinePrompt1M:     10,
		BaselineCompletion1M: 30,
		MaxDiscountRatio:     0.5,
		FeeMultiplier:        1,
	}
	const budget, capIn, capOut = 35.0, 7.0, 21.0
	cases := []struct {
		name                       string
		bare                       BarePrice
		wantPrompt, wantCompletion float64
	}{
		{"低输入高输出 2 折 / 6 折：C_out 截断，余量回到输入", BarePrice{Prompt1M: 2, Completion1M: 18}, 3.5, 21},
		{"高输入低输出 6.5 折 / 2 折：余量对半", BarePrice{Prompt1M: 6.5, Completion1M: 6}, 6.875, 7.5},
		{"输入贴近 C_in：C_in 截断，第三行把余量还给输出", BarePrice{Prompt1M: 6.9, Completion1M: 2}, 7, 7},
		{"S = 0：正好压在加权红线上", BarePrice{Prompt1M: 5, Completion1M: 15}, 5, 15},
		{"S = 0：偏科端点压在红线上", BarePrice{Prompt1M: 6.5, Completion1M: 9}, 6.5, 9},
		{"两项都低：余量对半，都没碰到单项上限", BarePrice{Prompt1M: 1, Completion1M: 3}, 4.5, 17},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict := ComputeMaxPrice(line, tc.bare)
			if !verdict.WithinRedLine {
				t.Fatalf("裸价 %+v 应当入池", tc.bare)
			}
			got := verdict.MaxPrice
			if !near(got.Prompt, tc.wantPrompt) || !near(got.Completion, tc.wantCompletion) {
				t.Errorf("max_price = %+v，期望 prompt=%v completion=%v", got, tc.wantPrompt, tc.wantCompletion)
			}
			if got.Request != 0 {
				t.Errorf("max_price.request = %v，期望 0", got.Request)
			}
			assertBlendedInvariants(t, got, tc.bare, budget, capIn, capOut)
		})
	}

	rejected := []struct {
		name string
		bare BarePrice
	}{
		{"加权超预算", BarePrice{Prompt1M: 5, Completion1M: 15.001}},
		{"输入超 C_in，加权仍在预算内", BarePrice{Prompt1M: 7.001, Completion1M: 1}},
		{"输出超 C_out，加权仍在预算内", BarePrice{Prompt1M: 1, Completion1M: 21.001}},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			if verdict := ComputeMaxPrice(line, tc.bare); verdict.WithinRedLine {
				t.Errorf("裸价 %+v 不应入池，得到 %+v", tc.bare, verdict.MaxPrice)
			}
		})
	}
}

func assertBlendedInvariants(t *testing.T, got MaxPrice, bare BarePrice, budget, capIn, capOut float64) {
	t.Helper()
	const tolerance = 1e-9
	if weighted := 4*got.Prompt + got.Completion; weighted > budget+tolerance {
		t.Errorf("4*M_p + M_c = %v，超过预算 %v", weighted, budget)
	}
	if got.Prompt < bare.Prompt1M || got.Prompt > capIn+tolerance {
		t.Errorf("M_p = %v，不在 [p0=%v, C_in=%v] 内", got.Prompt, bare.Prompt1M, capIn)
	}
	if got.Completion < bare.Completion1M || got.Completion > capOut+tolerance {
		t.Errorf("M_c = %v，不在 [c0=%v, C_out=%v] 内", got.Completion, bare.Completion1M, capOut)
	}
}

func TestComputeMaxPriceBlendedInvariantsWithFee(t *testing.T) {
	line := RedLine{
		PriceMode:            PriceModeBlended,
		BaselinePrompt1M:     3,
		BaselineCompletion1M: 15,
		MaxDiscountRatio:     0.5,
		FeeMultiplier:        1.055,
	}
	const kIn, kOut = 1.5 / 1.055, 7.5 / 1.055
	const budget, capIn, capOut = 4*kIn + kOut, 1.4 * kIn, 1.4 * kOut
	const steps = 40
	admitted := 0
	for i := 1; i <= steps; i++ {
		for j := 1; j <= steps; j++ {
			bare := BarePrice{Prompt1M: capIn * float64(i) / steps, Completion1M: capOut * float64(j) / steps}
			verdict := ComputeMaxPrice(line, bare)
			wantWithin := 4*bare.Prompt1M+bare.Completion1M <= budget
			if verdict.WithinRedLine != wantWithin {
				t.Fatalf("裸价 %+v：WithinRedLine = %v，期望 %v", bare, verdict.WithinRedLine, wantWithin)
			}
			if !verdict.WithinRedLine {
				continue
			}
			admitted++
			assertBlendedInvariants(t, verdict.MaxPrice, bare, budget, capIn, capOut)
		}
	}
	if admitted < steps {
		t.Fatalf("只有 %d 个格点入池，用例没有覆盖到红线以内的区域", admitted)
	}

	onLine := BarePrice{Prompt1M: kIn * 1.3, Completion1M: budget - 4*kIn*1.3}
	verdict := ComputeMaxPrice(line, onLine)
	if !verdict.WithinRedLine {
		t.Fatalf("压在红线上的端点 %+v 被浮点误差误杀", onLine)
	}
	assertBlendedInvariants(t, verdict.MaxPrice, onLine, budget, capIn, capOut)
	if !near(verdict.MaxPrice.Prompt, onLine.Prompt1M) || !near(verdict.MaxPrice.Completion, onLine.Completion1M) {
		t.Errorf("S = 0 时 max_price = %+v，期望等于裸价 %+v", verdict.MaxPrice, onLine)
	}
}

func TestComputeMaxPriceRejectsOverflowingIntermediates(t *testing.T) {
	const huge = math.MaxFloat64
	cases := []struct {
		name string
		line RedLine
		bare BarePrice
	}{
		{"K_in 和 K_out 溢出为 +Inf",
			RedLine{BaselinePrompt1M: huge / 2, BaselineCompletion1M: huge / 2, MaxDiscountRatio: 1, FeeMultiplier: 0.01},
			BarePrice{Prompt1M: 1e300, Completion1M: 1e300}},
		{"只有 K_out 溢出为 +Inf",
			RedLine{BaselinePrompt1M: 10, BaselineCompletion1M: huge / 2, MaxDiscountRatio: 1, FeeMultiplier: 0.01},
			BarePrice{Prompt1M: 1, Completion1M: 1e300}},
		{"B 溢出为 +Inf",
			RedLine{BaselinePrompt1M: huge / 8, BaselineCompletion1M: huge / 8, MaxDiscountRatio: 1, FeeMultiplier: 0.5},
			BarePrice{Prompt1M: 1e300, Completion1M: 1e300}},
		{"含费成本溢出为 +Inf",
			RedLine{BaselinePrompt1M: huge / 1000, BaselineCompletion1M: huge / 1000, MaxDiscountRatio: 1, FeeMultiplier: 100},
			BarePrice{Prompt1M: huge / 2, Completion1M: 1}},
		{"加权折数的分母溢出",
			RedLine{BaselinePrompt1M: huge / 4, BaselineCompletion1M: huge / 4, MaxDiscountRatio: 0.01, FeeMultiplier: 100},
			BarePrice{Prompt1M: 1, Completion1M: 1}},
		{"K_in 下溢为 0",
			RedLine{BaselinePrompt1M: math.SmallestNonzeroFloat64, BaselineCompletion1M: 30, MaxDiscountRatio: 0.5, FeeMultiplier: 100},
			BarePrice{Prompt1M: math.SmallestNonzeroFloat64, Completion1M: 0.1}},
	}
	for _, tc := range cases {
		for _, mode := range []PriceMode{PriceModeStrict, PriceModeBlended} {
			t.Run(tc.name+"/"+string(mode), func(t *testing.T) {
				line := tc.line
				line.PriceMode = mode
				verdict := ComputeMaxPrice(line, tc.bare)
				if verdict != (PriceVerdict{}) {
					t.Errorf("中间量溢出时应当返回零值，得到 %+v", verdict)
				}
				if _, err := json.Marshal(verdict.MaxPrice); err != nil {
					t.Errorf("MaxPrice 无法编码成 JSON: %v", err)
				}
			})
		}
	}
}

func TestComputeMaxPriceRejectsInvalidInputs(t *testing.T) {
	valid := RedLine{PriceMode: PriceModeBlended, BaselinePrompt1M: 10, BaselineCompletion1M: 30, MaxDiscountRatio: 0.5, FeeMultiplier: 1.055}
	bare := BarePrice{Prompt1M: 1, Completion1M: 2}
	if !ComputeMaxPrice(valid, bare).WithinRedLine {
		t.Fatal("基准用例应当入池")
	}
	cases := []struct {
		name   string
		mutate func(*RedLine, *BarePrice)
	}{
		{"fee_multiplier 为 0", func(l *RedLine, _ *BarePrice) { l.FeeMultiplier = 0 }},
		{"fee_multiplier 为负", func(l *RedLine, _ *BarePrice) { l.FeeMultiplier = -1 }},
		{"红线为 0", func(l *RedLine, _ *BarePrice) { l.MaxDiscountRatio = 0 }},
		{"基准价为 NaN", func(l *RedLine, _ *BarePrice) { l.BaselinePrompt1M = math.NaN() }},
		{"基准价为 Inf", func(l *RedLine, _ *BarePrice) { l.BaselineCompletion1M = math.Inf(1) }},
		{"裸价为 0", func(_ *RedLine, b *BarePrice) { b.Prompt1M = 0 }},
		{"裸价为 NaN", func(_ *RedLine, b *BarePrice) { b.Completion1M = math.NaN() }},
		{"未知的 price_mode", func(l *RedLine, _ *BarePrice) { l.PriceMode = "cheapest" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			line, price := valid, bare
			tc.mutate(&line, &price)
			if verdict := ComputeMaxPrice(line, price); verdict.WithinRedLine || verdict.MaxPrice != (MaxPrice{}) {
				t.Errorf("不合法的输入不应入池，得到 %+v", verdict)
			}
		})
	}
}
