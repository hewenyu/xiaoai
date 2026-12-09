package router

import (
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/hewenyu/xiaoai/internal/openrouter"
)

func TestClusterAnchorSplits100_104_108IntoTwoClusters(t *testing.T) {
	h := newHarness(t, start, baseGlobal(), baseGroup("smart", ModelCandidate{modelA, 1}))
	h.fetcher.set(modelA,
		flat("p100", "fp4", 100),
		flat("p104", "fp16", 104),
		flat("p108", "fp32", 108),
	)
	h.refresh()

	assertTags(t, h.selectTags(RouteRequest{Model: "smart"}), "p104", "p100", "p108")
}

func TestClusterBoundaryIsInclusiveAtFivePercent(t *testing.T) {
	candidate := func(tag string, cost float64, rank int) Candidate {
		return Candidate{ProviderTag: tag, ModelID: modelA, WeightedRealCost1M: cost, quantRank: rank, Tier: 1}
	}
	cases := []struct {
		name string
		in   []Candidate
		want []string
	}{
		{"正好 1.05 倍归入同簇", []Candidate{candidate("anchor", 100, 2), candidate("edge", 105, 6)}, []string{"edge", "anchor"}},
		{"略超 1.05 倍另起一簇", []Candidate{candidate("anchor", 100, 2), candidate("over", 105.001, 6)}, []string{"anchor", "over"}},
		{"新簇以第一个超出者为锚点", []Candidate{
			candidate("a", 100, 1), candidate("b", 105, 2), candidate("c", 106, 3), candidate("d", 111.3, 6), candidate("e", 111.4, 5),
		}, []string{"b", "a", "d", "c", "e"}},
		{"单个端点", []Candidate{candidate("only", 42, 1)}, []string{"only"}},
		{"空列表", nil, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertTags(t, tagsOf(clusterSort(tc.in)), tc.want...)
		})
	}
}

func TestWithinClusterPrefersPrecisionThenTierThenThroughput(t *testing.T) {
	h := newHarness(t, start, baseGlobal(), baseGroup("smart",
		ModelCandidate{modelA, 1}, ModelCandidate{modelB, 2}))
	h.fetcher.set(modelA,
		flat("a-fp8", "fp8", 100),
		flat("a-fp16-slow", "fp16", 102, withThroughput(20)),
		flat("a-fp16-fast", "fp16", 102.5, withThroughput(90)),
		flat("a-unknown", "", 103, withThroughput(10)),
		flat("a-int4", "int4", 100.5),
		flat("a-exotic", "q5_k_m", 100.2),
	)
	h.fetcher.set(modelB,
		flat("b-fp16", "fp16", 104, withThroughput(5)),
		flat("b-fp8", "fp8", 104.5),
		flat("b-fp32", "fp32", 104.9),
		flat("b-bf16", "bf16", 101, withThroughput(5)),
	)
	h.refresh()

	assertTags(t, h.selectTags(RouteRequest{Model: "smart"}),
		"b-fp32",
		"b-bf16", "b-fp16",
		"a-fp16-fast", "a-fp16-slow", "a-unknown",
		"b-fp8", "a-fp8",
		"a-int4",
		"a-exotic",
	)
}

func TestQuantRankOrder(t *testing.T) {
	ladder := [][]string{
		{"fp32"},
		{"bf16", "fp16", "unknown"},
		{"mxfp8", "fp8"},
		{"int8", "fp6"},
		{"nvfp4", "mxfp4", "fp4"},
		{"int4"},
		{"q4_k_m", "awq"},
	}
	for i, tier := range ladder {
		for _, quant := range tier {
			if got := quantRank(quant); got != quantRank(tier[0]) {
				t.Errorf("quantRank(%s) = %d，期望与 %s 相同", quant, got, tier[0])
			}
		}
		if i > 0 && quantRank(tier[0]) >= quantRank(ladder[i-1][0]) {
			t.Errorf("quantRank(%s) 应当低于 quantRank(%s)", tier[0], ladder[i-1][0])
		}
	}
}

func TestSelectionIsIndependentOfInputOrder(t *testing.T) {
	alpha := []openrouter.Endpoint{
		flat("a1", "fp4", 100),
		flat("a2", "fp16", 104),
		flat("a3", "fp32", 108),
		flat("a4", "fp8", 108, withThroughput(70)),
		flat("a5", "fp8", 108, withThroughput(70)),
		flat("a6", "int4", 113.3),
		flat("a7", "fp16", 130, withoutTelemetry()),
		flat("a8", "fp4", 90, withoutTelemetry()),
	}
	beta := []openrouter.Endpoint{
		flat("b1", "fp16", 104),
		flat("b2", "fp4", 100),
		flat("b3", "fp32", 113.39),
		flat("b4", "fp8", 119),
		flat("b5", "fp32", 94, withoutTelemetry()),
	}
	want := []string{
		"b1", "a2", "b2", "a1",
		"b3", "a3", "a4", "a5", "a6",
		"b4",
		"b5", "a8",
		"a7",
	}
	global := baseGlobal()
	global.AllowNullTelemetry = true
	rng := rand.New(rand.NewPCG(7, 11))
	for round := range 50 {
		models := []ModelCandidate{{modelA, 1}, {modelB, 2}}
		a, b := slices.Clone(alpha), slices.Clone(beta)
		rng.Shuffle(len(models), func(i, j int) { models[i], models[j] = models[j], models[i] })
		rng.Shuffle(len(a), func(i, j int) { a[i], a[j] = a[j], a[i] })
		rng.Shuffle(len(b), func(i, j int) { b[i], b[j] = b[j], b[i] })

		h := newHarness(t, start, global, baseGroup("smart", models...))
		h.fetcher.set(modelA, a...)
		h.fetcher.set(modelB, b...)
		h.refresh()
		if got := h.selectTags(RouteRequest{Model: "smart"}); !slices.Equal(got, want) {
			t.Fatalf("第 %d 轮打乱后升舱顺序 = %v，期望 %v", round, got, want)
		}
	}
}

func TestUnmeasuredEndpointsRankAfterEveryMeasuredOne(t *testing.T) {
	global := baseGlobal()
	global.AllowNullTelemetry = true
	h := newHarness(t, start, global, baseGroup("smart", ModelCandidate{modelA, 1}))
	h.fetcher.set(modelA,
		flat("blind-cheap-fp32", "fp32", 50, withoutTelemetry()),
		flat("seen-pricey-int4", "int4", 200),
		flat("seen-cheap-fp4", "fp4", 100),
		flat("blind-mid-fp4", "fp4", 51, func(ep *openrouter.Endpoint) {
			ep.UptimeLast30m = nil
		}),
	)
	h.refresh()

	selection, err := h.router.SelectCandidates(RouteRequest{Model: "smart", Protocol: ProtocolMessages})
	if err != nil {
		t.Fatalf("SelectCandidates: %v", err)
	}
	assertTags(t, tagsOf(selection.Candidates), "seen-cheap-fp4", "seen-pricey-int4", "blind-cheap-fp32", "blind-mid-fp4")
	for _, c := range selection.Candidates {
		if want := c.ProviderTag == "seen-cheap-fp4" || c.ProviderTag == "seen-pricey-int4"; c.HasCompleteTelemetry != want {
			t.Errorf("%s 的 HasCompleteTelemetry = %v，期望 %v", c.ProviderTag, c.HasCompleteTelemetry, want)
		}
	}
}

func TestFilteredCheapestEndpointIsNotAGhostAnchor(t *testing.T) {
	newRouter := func(t *testing.T) *harness {
		h := newHarness(t, start, baseGlobal(), baseGroup("smart", ModelCandidate{modelA, 1}))
		h.fetcher.set(modelA,
			flat("p100-no-tools", "fp32", 100, withParams("max_tokens")),
			flat("p104", "fp4", 104),
			flat("p108", "fp16", 108),
		)
		h.refresh()
		return h
	}

	t.Run("不过滤时 100 是锚点，108 在第二簇", func(t *testing.T) {
		h := newRouter(t)
		assertTags(t, h.selectTags(RouteRequest{Model: "smart"}), "p100-no-tools", "p104", "p108")
	})
	t.Run("请求带工具：100 被过滤，104 成为锚点，108 归入同簇并按精度排前", func(t *testing.T) {
		h := newRouter(t)
		assertTags(t, h.selectTags(RouteRequest{Model: "smart", HasTools: true}), "p108", "p104")
	})
	t.Run("100 进入冷却池：同样不当锚点", func(t *testing.T) {
		h := newRouter(t)
		h.router.MarkCooldown(keyOf(modelA, "p100-no-tools", "fp32"), 90*time.Second, "upstream_5xx")
		assertTags(t, h.selectTags(RouteRequest{Model: "smart"}), "p108", "p104")
	})
}

func TestRequestLevelFilters(t *testing.T) {
	group := baseGroup("smart", ModelCandidate{modelA, 1})
	group.Filters.AllowedQuantizations = []string{"fp8", "fp16", "FP4"}
	h := newHarness(t, start, baseGlobal(), group)
	h.fetcher.set(modelA,
		flat("roomy", "fp16", 100),
		flat("small-output", "fp16", 110, func(ep *openrouter.Endpoint) { ep.MaxCompletionTokens = ptr(4096) }),
		flat("small-prompt", "fp16", 120, func(ep *openrouter.Endpoint) { ep.MaxPromptTokens = ptr(8000) }),
		flat("small-context", "fp16", 130, func(ep *openrouter.Endpoint) { ep.ContextLength = 16000 }),
		flat("no-tools", "fp16", 140, withParams("response_format")),
		flat("no-structured", "fp16", 150, withParams("tools")),
		flat("structured-only", "fp16", 160, withParams("structured_outputs")),
		flat("low-precision", "fp4", 170),
	)
	h.refresh()

	everyone := []string{"roomy", "small-output", "small-prompt", "small-context", "no-tools", "no-structured", "structured-only", "low-precision"}
	cases := []struct {
		name string
		req  RouteRequest
		want []string
	}{
		{"没有约束", RouteRequest{}, everyone},
		{"输出正好等于 max_completion_tokens", RouteRequest{MaxOutputTokens: 4096}, everyone},
		{"输出超过 max_completion_tokens", RouteRequest{MaxOutputTokens: 4097},
			[]string{"roomy", "small-prompt", "small-context", "no-tools", "no-structured", "structured-only", "low-precision"}},
		{"输入正好等于 max_prompt_tokens", RouteRequest{EstPromptTokens: 8000}, everyone},
		{"输入超过 max_prompt_tokens", RouteRequest{EstPromptTokens: 8001},
			[]string{"roomy", "small-output", "small-context", "no-tools", "no-structured", "structured-only", "low-precision"}},
		{"带工具", RouteRequest{HasTools: true},
			[]string{"roomy", "small-output", "small-prompt", "small-context", "no-structured", "low-precision"}},
		{"结构化输出：structured_outputs 或 response_format 都算", RouteRequest{HasStructuredOutput: true},
			[]string{"roomy", "small-output", "small-prompt", "small-context", "no-tools", "structured-only", "low-precision"}},
		{"工具加结构化输出", RouteRequest{HasTools: true, HasStructuredOutput: true},
			[]string{"roomy", "small-output", "small-prompt", "small-context", "low-precision"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.Model = "smart"
			got := h.selectTags(tc.req)
			slices.Sort(got)
			want := slices.Clone(tc.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("存活端点 = %v，期望 %v", got, want)
			}
		})
	}
}

func TestContextOverflowDropsSmallContextEndpoint(t *testing.T) {
	h := newHarness(t, start, baseGlobal(), baseGroup("smart", ModelCandidate{modelA, 1}))
	h.fetcher.set(modelA,
		flat("roomy", "fp16", 100),
		flat("small-context", "fp16", 90, func(ep *openrouter.Endpoint) { ep.ContextLength = 16000 }),
	)
	h.refresh()

	assertTags(t, h.selectTags(RouteRequest{Model: "smart", EstPromptTokens: 12000, MaxOutputTokens: 4000}), "small-context", "roomy")
	assertTags(t, h.selectTags(RouteRequest{Model: "smart", EstPromptTokens: 12000, MaxOutputTokens: 4001}), "roomy")
}

func TestContextCheckDoesNotOverflowOnHugeTokenCounts(t *testing.T) {
	h := newHarness(t, start, baseGlobal(), baseGroup("smart", ModelCandidate{modelA, 1}))
	h.fetcher.set(modelA,
		flat("roomy", "fp16", 100),
		flat("unknown-context", "fp16", 110, func(ep *openrouter.Endpoint) { ep.ContextLength = 0 }),
	)
	h.refresh()

	cases := []struct {
		name string
		req  RouteRequest
	}{
		{"MaxOutputTokens 为 math.MaxInt", RouteRequest{EstPromptTokens: 12000, MaxOutputTokens: math.MaxInt}},
		{"两者都是 math.MaxInt", RouteRequest{EstPromptTokens: math.MaxInt, MaxOutputTokens: math.MaxInt}},
		{"EstPromptTokens 为 math.MaxInt", RouteRequest{EstPromptTokens: math.MaxInt, MaxOutputTokens: 1}},
		{"只有输出就超过 context_length", RouteRequest{MaxOutputTokens: 128001}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.Model = "smart"
			assertTags(t, h.selectTags(tc.req), "unknown-context")
		})
	}
	assertTags(t, h.selectTags(RouteRequest{Model: "smart", EstPromptTokens: 120000, MaxOutputTokens: 8000}), "roomy", "unknown-context")
}

func TestToolsQuantizationsNarrowAdmittedPrecisions(t *testing.T) {
	endpoints := []openrouter.Endpoint{
		flat("fp4", "fp4", 100),
		flat("fp8", "fp8", 120),
		flat("fp16", "fp16", 140),
	}
	cases := []struct {
		name           string
		allowed, tools []string
		req            RouteRequest
		want           []string
	}{
		{"tools_quantizations 只约束带工具的请求", nil, []string{"FP16"}, RouteRequest{}, []string{"fp4", "fp8", "fp16"}},
		{"带工具时只留 tools_quantizations", nil, []string{"FP16"}, RouteRequest{HasTools: true}, []string{"fp16"}},
		{"结构化输出同样受约束", nil, []string{"fp16", "fp8"}, RouteRequest{HasStructuredOutput: true}, []string{"fp8", "fp16"}},
		{"没配 tools_quantizations 时入池的精度都可用", []string{"fp8", "fp16"}, nil, RouteRequest{HasTools: true}, []string{"fp8", "fp16"}},
		{"两个都没配时不限精度", nil, nil, RouteRequest{HasTools: true}, []string{"fp4", "fp8", "fp16"}},
		{"配了之后只留入池精度里的子集", []string{"fp8", "fp16"}, []string{"fp16"}, RouteRequest{HasTools: true}, []string{"fp16"}},
		{"tools_quantizations 不能放回白名单外的精度", []string{"fp8", "fp16"}, []string{"fp4", "fp16"}, RouteRequest{HasTools: true}, []string{"fp16"}},
		{"白名单照常约束不带工具的请求", []string{"fp8", "fp16"}, []string{"fp16"}, RouteRequest{}, []string{"fp8", "fp16"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			group := baseGroup("smart", ModelCandidate{modelA, 1})
			group.Filters.AllowedQuantizations = tc.allowed
			group.Filters.ToolsQuantizations = tc.tools
			h := newHarness(t, start, baseGlobal(), group)
			h.fetcher.set(modelA, endpoints...)
			h.refresh()
			tc.req.Model = "smart"
			assertTags(t, h.selectTags(tc.req), tc.want...)
		})
	}
}

func TestPromptTierRepricingPerRequest(t *testing.T) {
	group := baseGroup("smart", ModelCandidate{modelA, 1})
	group.PriceMode = openrouter.PriceModeStrict
	h := newHarness(t, start, baseGlobal(), group)
	h.fetcher.set(modelA,
		endpoint("tier-breaks-line", "fp16", 10, 10, withOverrides(openrouter.PricingOverride{
			Prompt: ptr(perToken(60)), MinPromptTokens: ptr(50000.0),
		})),
		endpoint("tier-stays-under", "fp16", 20, 20, withOverrides(openrouter.PricingOverride{
			Prompt: ptr(perToken(40)), Completion: ptr(perToken(45)), MinPromptTokens: ptr(50000.0),
		})),
		endpoint("flat", "fp16", 30, 30),
	)
	h.refresh()

	assertTags(t, h.selectTags(RouteRequest{Model: "smart"}), "tier-breaks-line", "tier-stays-under", "flat")
	assertTags(t, h.selectTags(RouteRequest{Model: "smart", EstPromptTokens: 50000}), "tier-breaks-line", "tier-stays-under", "flat")

	selection, err := h.router.SelectCandidates(RouteRequest{Model: "smart", Protocol: ProtocolMessages, EstPromptTokens: 50001})
	if err != nil {
		t.Fatalf("SelectCandidates: %v", err)
	}
	assertTags(t, tagsOf(selection.Candidates), "flat", "tier-stays-under")
	repriced := selection.Candidates[1]
	if repriced.BarePrompt1M < 39.999 || repriced.BarePrompt1M > 40.001 || repriced.BareCompletion1M < 44.999 || repriced.BareCompletion1M > 45.001 {
		t.Errorf("阶梯价重算后的裸价 = %v / %v，期望 40 / 45", repriced.BarePrompt1M, repriced.BareCompletion1M)
	}
	if repriced.WeightedRealCost1M < 204.99 || repriced.WeightedRealCost1M > 205.01 {
		t.Errorf("阶梯价重算后的加权成本 = %v，期望 205", repriced.WeightedRealCost1M)
	}

	again := h.selectTags(RouteRequest{Model: "smart"})
	assertTags(t, again, "tier-breaks-line", "tier-stays-under", "flat")
}

func TestSelectCandidatesRejectsUnroutableRequests(t *testing.T) {
	messagesOnly := baseGroup("messages-only", ModelCandidate{modelA, 1})
	messagesOnly.ID, messagesOnly.Protocol = 2, ProtocolMessages
	responsesOnly := baseGroup("responses-only", ModelCandidate{modelA, 1})
	responsesOnly.ID, responsesOnly.Protocol = 3, ProtocolResponses
	disabled := baseGroup("disabled", ModelCandidate{modelA, 1})
	disabled.ID, disabled.Enabled = 4, false
	pricey := baseGroup("pricey", ModelCandidate{modelA, 1})
	pricey.ID, pricey.BaselinePrompt1M, pricey.BaselineCompletion1M = 5, 1, 1
	broken := baseGroup("broken", ModelCandidate{modelA, 1})
	broken.ID, broken.MaxDiscountRatio = 6, 0

	h := newHarness(t, start, baseGlobal(), baseGroup("both", ModelCandidate{modelA, 1}),
		messagesOnly, responsesOnly, disabled, pricey, broken)
	if _, err := h.router.SelectCandidates(RouteRequest{Model: "both", Protocol: ProtocolMessages}); !errors.Is(err, ErrNoSnapshot) {
		t.Fatalf("Refresh 之前的错误 = %v，期望 ErrNoSnapshot", err)
	}
	h.fetcher.set(modelA, flat("p100", "fp16", 100))
	h.refresh()

	cases := []struct {
		name string
		req  RouteRequest
		want error
	}{
		{"both 接 messages", RouteRequest{Model: "both", Protocol: ProtocolMessages}, nil},
		{"both 接 responses", RouteRequest{Model: "both", Protocol: ProtocolResponses}, nil},
		{"both 不接受 both 作为请求协议", RouteRequest{Model: "both", Protocol: ProtocolBoth}, ErrProtocolMismatch},
		{"未知协议", RouteRequest{Model: "both", Protocol: "chat"}, ErrProtocolMismatch},
		{"messages 组接 messages", RouteRequest{Model: "messages-only", Protocol: ProtocolMessages}, nil},
		{"messages 组拒 responses", RouteRequest{Model: "messages-only", Protocol: ProtocolResponses}, ErrProtocolMismatch},
		{"responses 组拒 messages", RouteRequest{Model: "responses-only", Protocol: ProtocolMessages}, ErrProtocolMismatch},
		{"responses 组接 responses", RouteRequest{Model: "responses-only", Protocol: ProtocolResponses}, nil},
		{"虚拟模型不存在", RouteRequest{Model: "nope", Protocol: ProtocolMessages}, ErrUnknownModel},
		{"候选模型的真实 ID 不是虚拟模型", RouteRequest{Model: modelA, Protocol: ProtocolMessages}, ErrUnknownModel},
		{"路由组停用", RouteRequest{Model: "disabled", Protocol: ProtocolMessages}, ErrGroupDisabled},
		{"全部端点超红线", RouteRequest{Model: "pricey", Protocol: ProtocolMessages}, ErrNoCandidates},
		{"配置不合法的路由组", RouteRequest{Model: "broken", Protocol: ProtocolMessages}, ErrGroupInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			selection, err := h.router.SelectCandidates(tc.req)
			if !errors.Is(err, tc.want) {
				t.Fatalf("错误 = %v，期望 %v", err, tc.want)
			}
			if tc.want != nil {
				if len(selection.Candidates) != 0 {
					t.Errorf("出错时仍返回了候选 %v", tagsOf(selection.Candidates))
				}
				return
			}
			assertTags(t, tagsOf(selection.Candidates), "p100")
			if selection.GroupAlias != tc.req.Model || selection.FailoverTTFTMs != 2500 || selection.CooldownSec != 90 || selection.MinThroughputP90TPS != 0 {
				t.Errorf("Selection = %+v，期望带上路由组的别名、failover_ttft_ms、cooldown_sec 和未配置的吞吐阈值 0", selection)
			}
		})
	}
}

func TestSelectedCandidateCarriesLockedPrice(t *testing.T) {
	global := baseGlobal()
	global.FeeMultiplier = 1.055
	group := baseGroup("smart", ModelCandidate{modelA, 2})
	group.BaselinePrompt1M, group.BaselineCompletion1M = 10, 30
	group.Filters.MinThroughputP90TPS = 30
	h := newHarness(t, start, global, group)
	h.fetcher.set(modelA, endpoint("acme/fp8", "FP8", 2, 18))
	h.refresh()

	selection, err := h.router.SelectCandidates(RouteRequest{Model: "smart", Protocol: ProtocolResponses})
	if err != nil {
		t.Fatalf("SelectCandidates: %v", err)
	}
	if selection.MinThroughputP90TPS != 30 {
		t.Errorf("Selection.MinThroughputP90TPS = %v，期望路由组的 min_throughput_p90_tps 30", selection.MinThroughputP90TPS)
	}
	c := selection.Candidates[0]
	if c.Key != "acme/alpha|acme/fp8|fp8" || c.ModelID != modelA || c.Tier != 2 || c.Quantization != "fp8" {
		t.Errorf("候选标识 = %q %q tier=%d quant=%q", c.Key, c.ModelID, c.Tier, c.Quantization)
	}
	const kIn, kOut = 5 / 1.055, 15 / 1.055
	const budget = 4*kIn + kOut
	wantCompletion := 1.4 * kOut
	wantPrompt := (budget - wantCompletion) / 4
	if diff := c.MaxPrice.Prompt - wantPrompt; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("max_price.prompt = %v，期望 %v", c.MaxPrice.Prompt, wantPrompt)
	}
	if diff := c.MaxPrice.Completion - wantCompletion; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("max_price.completion = %v，期望 %v", c.MaxPrice.Completion, wantCompletion)
	}
	if c.MaxPrice.Request != 0 {
		t.Errorf("max_price.request = %v，期望 0", c.MaxPrice.Request)
	}
	if diff := c.RealPrompt1M - 2.11; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("RealPrompt1M = %v，期望 2.11", c.RealPrompt1M)
	}
	if diff := c.WeightedDiscountRatio - (4*2.11+18.99)/70; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("WeightedDiscountRatio = %v，期望 %v", c.WeightedDiscountRatio, (4*2.11+18.99)/70)
	}
}
