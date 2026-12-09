package router

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/hewenyu/xiaoai/internal/openrouter"
)

func TestNormalizeSessionID(t *testing.T) {
	isSHA256Hex := func(s string) bool {
		return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == ""
	}
	if got := NormalizeSessionID(""); got != "" {
		t.Errorf("空串归一化成 %q，期望空串", got)
	}
	for _, plain := range []string{"sess-1", "会话-42", strings.Repeat("a", 256)} {
		if got := NormalizeSessionID(plain); got != plain {
			t.Errorf("NormalizeSessionID(%d 字节) 改写了输入", len(plain))
		}
	}
	hashed := map[string]string{
		"257 字符":  strings.Repeat("a", 257),
		"300 字符":  strings.Repeat("x", 300),
		"含换行":     "sess\n1",
		"含 NUL":   "sess\x001",
		"含 DEL":   "sess\x7f",
		"非法 UTF8": "sess\xff\xfe",
	}
	seen := map[string]string{}
	for name, raw := range hashed {
		got := NormalizeSessionID(raw)
		if !isSHA256Hex(got) {
			t.Errorf("%s 归一化成 %q，期望 64 位十六进制摘要", name, got)
		}
		if len(got) > MaxSessionIDLen {
			t.Errorf("%s 归一化后有 %d 字节，超过 %d", name, len(got), MaxSessionIDLen)
		}
		if other, dup := seen[got]; dup {
			t.Errorf("%s 和 %s 归一化成同一个键", name, other)
		}
		seen[got] = name
		if again := NormalizeSessionID(raw); again != got {
			t.Errorf("%s 两次归一化结果不同", name)
		}
	}
	if got := NormalizeSessionID("sess\n1"); got != "1e5113ed589f41272e3f9eaf8e3a19962bcf4935fdcbb4b53943aea53204ad73" {
		t.Errorf("含换行的 session_id 归一化成 %q，期望它的 SHA-256", got)
	}
}

func stickyHarness(t *testing.T, groups ...GroupConfig) *harness {
	t.Helper()
	h := newHarness(t, start, baseGlobal(), groups...)
	h.fetcher.set(modelA,
		flat("p100", "fp16", 100),
		flat("p120", "fp16", 120),
		flat("p140", "fp16", 140),
		flat("p160", "fp16", 160),
	)
	h.refresh()
	return h
}

func TestStickyPromotesBoundEndpointAndKeepsTheRestInOrder(t *testing.T) {
	h := stickyHarness(t, baseGroup("smart", ModelCandidate{modelA, 1}))
	assertTags(t, h.selectTags(RouteRequest{Model: "smart", SessionID: "sess-1"}), "p100", "p120", "p140", "p160")

	h.router.BindSession("smart", "sess-1", keyOf(modelA, "p140", "fp16"))
	assertTags(t, h.selectTags(RouteRequest{Model: "smart", SessionID: "sess-1"}), "p140", "p100", "p120", "p160")
	assertTags(t, h.selectTags(RouteRequest{Model: "smart", SessionID: "sess-2"}), "p100", "p120", "p140", "p160")
	assertTags(t, h.selectTags(RouteRequest{Model: "smart"}), "p100", "p120", "p140", "p160")

	h.router.BindSession("smart", "sess-1", keyOf(modelA, "p160", "fp16"))
	assertTags(t, h.selectTags(RouteRequest{Model: "smart", SessionID: "sess-1"}), "p160", "p100", "p120", "p140")

	h.router.BindSession("smart", "", keyOf(modelA, "p120", "fp16"))
	assertTags(t, h.selectTags(RouteRequest{Model: "smart"}), "p100", "p120", "p140", "p160")
}

func TestStickyIsIsolatedPerGroup(t *testing.T) {
	other := baseGroup("other", ModelCandidate{modelA, 1})
	other.ID = 2
	h := stickyHarness(t, baseGroup("smart", ModelCandidate{modelA, 1}), other)

	h.router.BindSession("smart", "shared-session", keyOf(modelA, "p140", "fp16"))
	assertTags(t, h.selectTags(RouteRequest{Model: "smart", SessionID: "shared-session"}), "p140", "p100", "p120", "p160")
	assertTags(t, h.selectTags(RouteRequest{Model: "other", SessionID: "shared-session"}), "p100", "p120", "p140", "p160")

	h.router.BindSession("other", "shared-session", keyOf(modelA, "p160", "fp16"))
	assertTags(t, h.selectTags(RouteRequest{Model: "smart", SessionID: "shared-session"}), "p140", "p100", "p120", "p160")
	assertTags(t, h.selectTags(RouteRequest{Model: "other", SessionID: "shared-session"}), "p160", "p100", "p120", "p140")
	if got := h.router.sticky.Len(); got != 2 {
		t.Errorf("同一个 session_id 在两个组应当各有一条记录，共 %d 条", got)
	}
}

func TestStickyKeyForOversizedSessionIDIsBounded(t *testing.T) {
	h := stickyHarness(t, baseGroup("smart", ModelCandidate{modelA, 1}))
	long := strings.Repeat("s", 300)
	h.router.BindSession("smart", long, keyOf(modelA, "p140", "fp16"))

	assertTags(t, h.selectTags(RouteRequest{Model: "smart", SessionID: long}), "p140", "p100", "p120", "p160")
	assertTags(t, h.selectTags(RouteRequest{Model: "smart", SessionID: long[:299]}), "p100", "p120", "p140", "p160")
	for key := range h.router.sticky.entries {
		if len(key.session) > MaxSessionIDLen || len(key.session) != 64 {
			t.Errorf("300 字符的 session_id 写入的键有 %d 字节，期望 64", len(key.session))
		}
	}
}

func TestStickyYieldsWhenEndpointCoolsDownOrLeavesThePool(t *testing.T) {
	h := stickyHarness(t, baseGroup("smart", ModelCandidate{modelA, 1}))
	stuck := keyOf(modelA, "p140", "fp16")
	h.router.BindSession("smart", "sess-1", stuck)
	req := RouteRequest{Model: "smart", SessionID: "sess-1"}
	assertTags(t, h.selectTags(req), "p140", "p100", "p120", "p160")

	h.router.MarkCooldown(stuck, 90*time.Second, "ttft_timeout")
	assertTags(t, h.selectTags(req), "p100", "p120", "p160")
	h.clock.Advance(t, 89*time.Second)
	assertTags(t, h.selectTags(req), "p100", "p120", "p160")
	h.clock.Advance(t, time.Second)
	assertTags(t, h.selectTags(req), "p140", "p100", "p120", "p160")

	h.fetcher.set(modelA,
		flat("p100", "fp16", 100),
		flat("p120", "fp16", 120),
		flat("p140", "fp16", 260),
		flat("p160", "fp16", 160),
	)
	h.refresh()
	assertTags(t, h.selectTags(req), "p100", "p120", "p160")

	h.fetcher.set(modelA,
		flat("p100", "fp16", 100),
		flat("p120", "fp16", 120),
		flat("p140", "fp16", 140, withParams("max_tokens")),
		flat("p160", "fp16", 160),
	)
	h.refresh()
	assertTags(t, h.selectTags(req), "p140", "p100", "p120", "p160")
	req.HasTools = true
	assertTags(t, h.selectTags(req), "p100", "p120", "p160")
}

func TestStickyExpiresAfterTTL(t *testing.T) {
	h := stickyHarness(t, baseGroup("smart", ModelCandidate{modelA, 1}))
	req := RouteRequest{Model: "smart", SessionID: "sess-1"}
	h.router.BindSession("smart", "sess-1", keyOf(modelA, "p140", "fp16"))

	h.clock.Advance(t, 299*time.Second)
	assertTags(t, h.selectTags(req), "p140", "p100", "p120", "p160")
	h.clock.Advance(t, time.Second)
	assertTags(t, h.selectTags(req), "p100", "p120", "p140", "p160")
	if got := h.router.sticky.Len(); got != 0 {
		t.Errorf("过期记录被读到后应当删除，还剩 %d 条", got)
	}

	h.router.BindSession("smart", "sess-1", keyOf(modelA, "p120", "fp16"))
	h.clock.Advance(t, 200*time.Second)
	h.router.BindSession("smart", "sess-1", keyOf(modelA, "p120", "fp16"))
	h.clock.Advance(t, 200*time.Second)
	assertTags(t, h.selectTags(req), "p120", "p100", "p140", "p160")
}

func TestStickyDisabledWhenTTLIsZero(t *testing.T) {
	global := baseGlobal()
	global.StickyTTLSec = 0
	h := newHarness(t, start, global, baseGroup("smart", ModelCandidate{modelA, 1}))
	h.fetcher.set(modelA, flat("p100", "fp16", 100), flat("p120", "fp16", 120))
	h.refresh()

	h.router.BindSession("smart", "sess-1", keyOf(modelA, "p120", "fp16"))
	assertTags(t, h.selectTags(RouteRequest{Model: "smart", SessionID: "sess-1"}), "p100", "p120")
	if got := h.router.sticky.Len(); got != 0 {
		t.Errorf("sticky_ttl_sec 为 0 时写入了 %d 条记录", got)
	}
}

func TestStickyCacheEvictsOldestAtCapacity(t *testing.T) {
	now := mustTime(start)
	cache := NewStickyCache(3)
	bind := func(session string, at time.Time, ttl time.Duration) {
		cache.Bind("g", session, EndpointKey("ep-"+session), at, ttl)
	}
	has := func(session string, at time.Time) bool {
		_, ok := cache.Lookup("g", session, at)
		return ok
	}

	bind("s1", now, time.Hour)
	bind("s2", now.Add(time.Second), time.Hour)
	bind("s3", now.Add(2*time.Second), time.Hour)
	bind("s1", now.Add(3*time.Second), time.Hour)
	bind("s4", now.Add(4*time.Second), time.Hour)

	at := now.Add(5 * time.Second)
	if cache.Len() != 3 {
		t.Fatalf("容量为 3 的缓存里有 %d 条", cache.Len())
	}
	if has("s2", at) {
		t.Error("s2 是最旧的一条，应当被淘汰")
	}
	for _, session := range []string{"s1", "s3", "s4"} {
		if !has(session, at) {
			t.Errorf("%s 不应被淘汰", session)
		}
	}

	bind("s5", now.Add(6*time.Second), time.Hour)
	if has("s3", now.Add(7*time.Second)) || !has("s1", now.Add(7*time.Second)) {
		t.Error("s1 被重新绑定过，下一个被淘汰的应当是 s3")
	}

	short := NewStickyCache(3)
	short.Bind("g", "a", "ep-a", now, time.Second)
	short.Bind("g", "b", "ep-b", now, time.Second)
	short.Bind("g", "c", "ep-c", now.Add(5*time.Second), time.Hour)
	if short.Len() != 1 {
		t.Errorf("写入时应当清掉队首已过期的记录，还剩 %d 条", short.Len())
	}

	big := NewStickyCache(0)
	for i := range DefaultStickyCapacity + 50 {
		big.Bind("g", fmt.Sprintf("s-%d", i), "ep", now, time.Hour)
	}
	if big.Len() != DefaultStickyCapacity {
		t.Errorf("默认容量下有 %d 条，期望 %d", big.Len(), DefaultStickyCapacity)
	}
	if _, ok := big.Lookup("g", "s-49", now); ok {
		t.Error("最早的 50 条应当被淘汰")
	}
	if _, ok := big.Lookup("g", "s-50", now); !ok {
		t.Error("第 51 条不应被淘汰")
	}
}

func TestCooldownPool(t *testing.T) {
	now := mustTime(start)
	pool := NewCooldownPool()
	a, b := EndpointKey("m/a|prov/a|fp8"), EndpointKey("m/b|prov/b|unknown")

	if pool.IsCoolingDown(a, now) {
		t.Error("空池里不应有冷却中的键")
	}
	pool.MarkCooldown(a, now, 90*time.Second, "upstream_5xx")
	pool.MarkCooldown(b, now, 20*time.Second, "ttft_timeout")
	pool.MarkCooldown(a, now.Add(10*time.Second), 20*time.Second, "不延长冷却的标记不改原因")
	pool.MarkCooldown(b, now.Add(5*time.Second), 25*time.Second, "throughput_below_sla")
	pool.MarkCooldown(b, now, 0, "时长为 0 的标记被忽略")

	if !pool.IsCoolingDown(a, now.Add(89*time.Second)) || pool.IsCoolingDown(a, now.Add(90*time.Second)) {
		t.Error("a 应当冷却到第 90 秒整：较短的重复标记不能缩短冷却")
	}
	if !pool.IsCoolingDown(b, now.Add(29*time.Second)) || pool.IsCoolingDown(b, now.Add(30*time.Second)) {
		t.Error("b 应当冷却到第 30 秒整")
	}

	got := pool.ListCooldowns(now.Add(10500 * time.Millisecond))
	want := []CooldownEntry{
		{Key: b, Until: now.Add(30 * time.Second), RemainingSec: 20, Reason: "throughput_below_sla"},
		{Key: a, Until: now.Add(90 * time.Second), RemainingSec: 80, Reason: "upstream_5xx"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("ListCooldowns = %+v，期望 %+v", got, want)
	}
	if list := pool.ListCooldowns(now.Add(45 * time.Second)); len(list) != 1 || list[0].Key != a {
		t.Errorf("第 45 秒的冷却列表 = %+v，期望只剩 a", list)
	}

	if !pool.ClearCooldown(a) {
		t.Error("ClearCooldown(a) 应当返回 true")
	}
	if pool.ClearCooldown(a) {
		t.Error("重复 ClearCooldown(a) 应当返回 false")
	}
	if pool.IsCoolingDown(a, now.Add(time.Second)) {
		t.Error("清除后 a 不应再冷却")
	}

	pool.MarkCooldown("m/c|prov/c|fp8", now.Add(time.Hour), time.Second, "")
	pool.mu.RLock()
	size := len(pool.entries)
	pool.mu.RUnlock()
	if size != 1 {
		t.Errorf("写入时应当清掉已过期的键，池里还有 %d 个", size)
	}
}

func TestCooldownReasonIsTruncatedAndDetached(t *testing.T) {
	now := mustTime(start)
	pool := NewCooldownPool()
	key := EndpointKey("m/a|prov/a|fp8")
	body := strings.Repeat("上游返回 502 ", 4096)
	reason := body[:300]
	pool.MarkCooldown(key, now, time.Minute, reason)

	list := pool.ListCooldowns(now)
	if len(list) != 1 {
		t.Fatalf("ListCooldowns = %+v，期望 1 条", list)
	}
	got := list[0].Reason
	if len(got) > maxAuditFieldLen || !utf8.ValidString(got) || !strings.HasPrefix(reason, got) || len(got) < maxAuditFieldLen-utf8.UTFMax {
		t.Errorf("Reason 长 %d 字节（合法 UTF-8=%v），期望是不超过 %d 字节、不切断字符的前缀", len(got), utf8.ValidString(got), maxAuditFieldLen)
	}
	if unsafe.StringData(got) == unsafe.StringData(reason) {
		t.Error("Reason 仍然引用调用方的底层数组，期望用 strings.Clone 复制")
	}
}

func TestAuditLogRingOverwritesOldestAndListsNewestFirst(t *testing.T) {
	ring := NewAuditLogRing()
	if got := ring.ListLogs(); len(got) != 0 {
		t.Fatalf("空缓冲区返回了 %d 条", len(got))
	}
	for i := range 3 {
		ring.Append(AuditEntry{Attempts: i})
	}
	if got := attemptsOf(ring.ListLogs()); !slices.Equal(got, []int{2, 1, 0}) {
		t.Errorf("未写满时 ListLogs = %v，期望最新在前的 [2 1 0]", got)
	}

	for i := 3; i < 250; i++ {
		ring.Append(AuditEntry{Attempts: i})
	}
	got := attemptsOf(ring.ListLogs())
	if len(got) != AuditLogCapacity || AuditLogCapacity != 200 {
		t.Fatalf("写入 250 条后有 %d 条，期望 200", len(got))
	}
	for i, attempts := range got {
		if attempts != 249-i {
			t.Fatalf("第 %d 条是 #%d，期望 #%d（最新在前，最旧的 50 条被覆写）", i, attempts, 249-i)
		}
	}

	snapshot := ring.ListLogs()
	snapshot[0].Attempts = -1
	if again := ring.ListLogs(); again[0].Attempts != 249 {
		t.Error("修改 ListLogs 的返回值影响了缓冲区")
	}
}

func attemptsOf(entries []AuditEntry) []int {
	out := make([]int, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Attempts)
	}
	return out
}

func TestAuditLogRingTruncatesAndDetachesStrings(t *testing.T) {
	body := []byte(strings.Repeat("x", 1<<16) + "session-in-a-large-body" + strings.Repeat("y", 1<<16))
	session := unsafe.String(&body[1<<16], len("session-in-a-large-body"))
	longError := strings.Repeat("错", 200)

	ring := NewAuditLogRing()
	ring.Append(AuditEntry{
		RequestID: session, GroupAlias: session, Protocol: session, SessionID: session, ModelID: session,
		ProviderTag: session, Quantization: session, Outcome: session, Error: longError,
		StatusCode: 503, Stream: true, TTFTMs: 12, DurationMs: 34, PromptTokens: 5, CompletionTokens: 6,
	})
	got := ring.ListLogs()[0]

	for name, field := range map[string]string{
		"RequestID": got.RequestID, "GroupAlias": got.GroupAlias, "Protocol": got.Protocol,
		"SessionID": got.SessionID, "ModelID": got.ModelID, "ProviderTag": got.ProviderTag,
		"Quantization": got.Quantization, "Outcome": got.Outcome,
	} {
		if field != "session-in-a-large-body" {
			t.Errorf("%s = %q，内容被改变", name, field)
		}
		if unsafe.StringData(field) == unsafe.StringData(session) {
			t.Errorf("%s 仍指向请求体的底层数组", name)
		}
	}
	if len(got.Error) > 256 || got.Error != strings.Repeat("错", 85) {
		t.Errorf("Error 截断成 %d 字节，期望 85 个完整的字（255 字节）", len(got.Error))
	}
	if got.StatusCode != 503 || !got.Stream || got.TTFTMs != 12 || got.DurationMs != 34 || got.PromptTokens != 5 || got.CompletionTokens != 6 {
		t.Errorf("数值字段被改变: %+v", got)
	}
}

func TestAuditLogRingConcurrentAppend(t *testing.T) {
	ring := NewAuditLogRing()
	const writers, each = 8, 100
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				ring.Append(AuditEntry{RequestID: fmt.Sprintf("w%d-%d", w, i)})
				ring.ListLogs()
			}
		}()
	}
	wg.Wait()
	logs := ring.ListLogs()
	if len(logs) != AuditLogCapacity {
		t.Fatalf("并发写入 %d 条后有 %d 条，期望 %d", writers*each, len(logs), AuditLogCapacity)
	}
	seen := make(map[string]struct{}, len(logs))
	for _, entry := range logs {
		if _, dup := seen[entry.RequestID]; dup || entry.RequestID == "" {
			t.Fatalf("缓冲区里出现重复或空的记录 %q", entry.RequestID)
		}
		seen[entry.RequestID] = struct{}{}
	}
}

func TestAdmissionFiltersRecordRejections(t *testing.T) {
	group := baseGroup("smart", ModelCandidate{modelA, 3})
	group.BlockedProviders = []string{"DeepInfra", "novita/fp8", "Shady Cloud"}
	group.Filters = Filters{
		MinContextLength:     32000,
		AllowedQuantizations: []string{"fp8", "fp16", "unknown"},
		MinUptime:            95,
		MaxTTFTP90Ms:         1500,
		MinThroughputP90TPS:  30,
	}
	h := newHarness(t, start, baseGlobal(), group)
	h.fetcher.set(modelA,
		flat("good", "fp16", 100),
		flat("good-unknown-quant", "", 101),
		flat("good", "fp8", 102),
		flat("deepinfra/fp8/flex", "fp8", 50),
		flat("DeepInfra", "fp8", 50),
		flat("novita/fp8", "fp8", 50),
		flat("novita/fp16", "fp16", 103),
		flat("shady", "fp8", 50, withProviderName("Shady Cloud")),
		flat("", "fp8", 50),
		flat("good", "fp16", 99),
		flat("tiny-context", "fp8", 50, func(ep *openrouter.Endpoint) { ep.ContextLength = 31999 }),
		flat("exact-context", "fp8", 104, func(ep *openrouter.Endpoint) { ep.ContextLength = 32000 }),
		flat("low-precision", "fp4", 50),
		flat("blind", "fp8", 50, withoutTelemetry()),
		flat("flaky", "fp8", 50, func(ep *openrouter.Endpoint) { ep.UptimeLast30m = ptr(94.9) }),
		flat("slow-first-token", "fp8", 50, func(ep *openrouter.Endpoint) { ep.LatencyLast30m.P90 = 1501 }),
		flat("at-latency-limit", "fp8", 104.5, func(ep *openrouter.Endpoint) { ep.LatencyLast30m = &openrouter.PercentileStats{P90: 1500} }),
		flat("slow-tokens", "fp8", 50, withThroughput(29.9)),
		flat("pricey", "fp8", 251),
		flat("down", "fp8", 50, func(ep *openrouter.Endpoint) { ep.Status = -1 }),
		flat("free-trap", "fp8", 50, func(ep *openrouter.Endpoint) { ep.Pricing.Discount = "1" }),
		flat("per-request", "fp8", 50, func(ep *openrouter.Endpoint) { ep.Pricing.Request = "0.002" }),
		flat("zero-price", "fp8", 50, func(ep *openrouter.Endpoint) { ep.Pricing.Prompt = "0" }),
	)
	h.refresh()

	assertTags(t, h.selectTags(RouteRequest{Model: "smart"}),
		"good", "good-unknown-quant", "novita/fp16", "good", "exact-context", "at-latency-limit")

	pool := h.router.LivePools(h.clock.Now()).Pools[0]
	got := make(map[string]string, len(pool.Rejected))
	for _, r := range pool.Rejected {
		if r.ModelID != modelA || r.Tier != 3 {
			t.Errorf("淘汰记录 %+v 的模型或 Tier 不对", r)
		}
		if r.Detail == "" {
			t.Errorf("淘汰记录 %s 没有 Detail", r.ProviderTag)
		}
		got[r.ProviderTag+"|"+r.Quantization] = r.Reason
	}
	want := map[string]string{
		"deepinfra/fp8/flex|fp8": ReasonBlockedProvider,
		"DeepInfra|fp8":          ReasonBlockedProvider,
		"novita/fp8|fp8":         ReasonBlockedProvider,
		"shady|fp8":              ReasonBlockedProvider,
		"|fp8":                   ReasonMissingProviderTag,
		"good|fp16":              ReasonDuplicateEndpoint,
		"tiny-context|fp8":       ReasonContextTooSmall,
		"low-precision|fp4":      ReasonQuantizationNotAllowed,
		"blind|fp8":              ReasonNullTelemetry,
		"flaky|fp8":              ReasonUptimeBelowMin,
		"slow-first-token|fp8":   ReasonLatencyAboveMax,
		"slow-tokens|fp8":        ReasonThroughputBelowMin,
		"pricey|fp8":             ReasonAboveRedLine,
		"down|fp8":               openrouter.ReasonEndpointStatusDown,
		"free-trap|fp8":          openrouter.ReasonFreeDiscountTrap,
		"per-request|fp8":        openrouter.ReasonNonzeroRequestFee,
		"zero-price|fp8":         openrouter.ReasonZeroOrNegativePrice,
	}
	if len(pool.Rejected) != len(want) {
		t.Errorf("淘汰记录有 %d 条，期望 %d 条", len(pool.Rejected), len(want))
	}
	for key, reason := range want {
		if got[key] != reason {
			t.Errorf("%s 的淘汰原因 = %q，期望 %q", key, got[key], reason)
		}
	}
}

func TestNullTelemetryPolicy(t *testing.T) {
	group := baseGroup("smart", ModelCandidate{modelA, 1})
	group.Filters = Filters{MinUptime: 95, MaxTTFTP90Ms: 1500, MinThroughputP90TPS: 30}
	endpoints := []openrouter.Endpoint{
		flat("complete", "fp8", 100),
		flat("all-null", "fp8", 100, withoutTelemetry()),
		flat("no-uptime", "fp8", 100, func(ep *openrouter.Endpoint) { ep.UptimeLast30m = nil }),
		flat("no-latency", "fp8", 100, func(ep *openrouter.Endpoint) { ep.LatencyLast30m = nil }),
		flat("no-throughput", "fp8", 100, func(ep *openrouter.Endpoint) { ep.ThroughputLast30m = nil }),
		flat("no-uptime-but-slow", "fp8", 100, func(ep *openrouter.Endpoint) {
			ep.UptimeLast30m = nil
			ep.LatencyLast30m = &openrouter.PercentileStats{P90: 9000}
		}),
		flat("no-latency-but-flaky", "fp8", 100, func(ep *openrouter.Endpoint) {
			ep.LatencyLast30m = nil
			ep.UptimeLast30m = ptr(50.0)
		}),
		flat("no-uptime-but-starved", "fp8", 100, func(ep *openrouter.Endpoint) {
			ep.UptimeLast30m = nil
			ep.ThroughputLast30m = &openrouter.PercentileStats{P90: 1}
		}),
	}
	reasons := func(h *harness) map[string]string {
		out := map[string]string{}
		for _, r := range h.router.LivePools(h.clock.Now()).Pools[0].Rejected {
			out[r.ProviderTag] = r.Reason
		}
		return out
	}

	t.Run("allow_null_telemetry=false：测速不完整一律淘汰", func(t *testing.T) {
		h := newHarness(t, start, baseGlobal(), group)
		h.fetcher.set(modelA, endpoints...)
		h.refresh()
		assertTags(t, h.selectTags(RouteRequest{Model: "smart"}), "complete")
		got := reasons(h)
		for _, tag := range []string{"all-null", "no-uptime", "no-latency", "no-throughput", "no-uptime-but-slow", "no-latency-but-flaky", "no-uptime-but-starved"} {
			if got[tag] != ReasonNullTelemetry {
				t.Errorf("%s 的淘汰原因 = %q，期望 null_telemetry", tag, got[tag])
			}
		}
	})
	t.Run("allow_null_telemetry=true：入池排队尾，已有的单项仍校验阈值", func(t *testing.T) {
		global := baseGlobal()
		global.AllowNullTelemetry = true
		h := newHarness(t, start, global, group)
		h.fetcher.set(modelA, endpoints...)
		h.refresh()
		assertTags(t, h.selectTags(RouteRequest{Model: "smart"}),
			"complete", "no-latency", "no-uptime", "all-null", "no-throughput")
		got := reasons(h)
		want := map[string]string{
			"no-uptime-but-slow":    ReasonLatencyAboveMax,
			"no-latency-but-flaky":  ReasonUptimeBelowMin,
			"no-uptime-but-starved": ReasonThroughputBelowMin,
		}
		if len(got) != len(want) {
			t.Errorf("淘汰记录 = %v，期望只有 %v", got, want)
		}
		for tag, reason := range want {
			if got[tag] != reason {
				t.Errorf("%s 的淘汰原因 = %q，期望 %q", tag, got[tag], reason)
			}
		}
	})
}

func TestLatencyFilterUsesMillisecondSource(t *testing.T) {
	group := baseGroup("smart", ModelCandidate{modelA, 1})
	group.Filters.MaxTTFTP90Ms = 1000
	h := newHarness(t, start, baseGlobal(), group)
	h.fetcher.set(modelA,
		flat("seconds-fast", "fp8", 100, func(ep *openrouter.Endpoint) {
			ep.LatencyLast30m = &openrouter.PercentileStats{P90: 0.9}
			ep.PerfLast30mByWorkload = &openrouter.PerfByWorkload{TextGeneration: &openrouter.WorkloadPerf{Latency: &openrouter.PercentileStats{P90: 900}}}
		}),
		flat("seconds-slow", "fp8", 100, func(ep *openrouter.Endpoint) {
			ep.LatencyLast30m = &openrouter.PercentileStats{P90: 1.2}
			ep.PerfLast30mByWorkload = &openrouter.PerfByWorkload{TextGeneration: &openrouter.WorkloadPerf{Latency: &openrouter.PercentileStats{P90: 1200}}}
		}),
	)
	h.refresh()

	selection, err := h.router.SelectCandidates(RouteRequest{Model: "smart", Protocol: ProtocolMessages})
	if err != nil {
		t.Fatalf("SelectCandidates: %v", err)
	}
	assertTags(t, tagsOf(selection.Candidates), "seconds-fast")
	if got := selection.Candidates[0].LatencyP90Ms; got == nil || *got != 900 {
		t.Errorf("LatencyP90Ms = %v，期望毫秒口径的 900", got)
	}
}

func TestActiveModelsAndLivePools(t *testing.T) {
	night := baseGroup("night", ModelCandidate{modelB, 2})
	night.ID, night.Protocol = 2, ProtocolResponses
	night.Schedule = Schedule{UTCStart: ptr(2200), UTCEnd: ptr(0)}
	off := baseGroup("off", ModelCandidate{modelA, 1})
	off.ID, off.Enabled = 3, false
	broken := baseGroup("broken", ModelCandidate{modelA, 1})
	broken.ID, broken.PriceMode = 4, "cheapest"
	day := baseGroup("day", ModelCandidate{modelA, 1})
	day.PriceMode = openrouter.PriceModeStrict

	global := baseGlobal()
	global.FeeMultiplier = 1.25
	h := newHarness(t, "2026-12-09T20:00:00Z", global, night, off, day, broken)
	h.fetcher.set(modelA,
		endpoint("cheap", "fp16", 8, 8, withThroughput(77), withOverrides(openrouter.PricingOverride{
			Prompt: ptr(perToken(4)), Completion: ptr(perToken(4)), UTCStart: ptr(1630), UTCEnd: ptr(30),
		})),
		endpoint("mid", "fp8", 12, 12),
		endpoint("over", "fp8", 41, 10),
	)
	h.fetcher.set(modelB, endpoint("b", "fp8", 10, 10))
	h.refresh()

	now := h.clock.Now()
	if got := h.router.ActiveModels(now); !slices.Equal(got, []ActiveModel{{Alias: "day", Protocol: ProtocolBoth}}) {
		t.Errorf("20:00 的 ActiveModels = %+v，期望只有 day", got)
	}

	h.router.MarkCooldown(keyOf(modelA, "mid", "fp8"), 45*time.Second, "ttft_timeout")
	h.clock.Advance(t, 4500*time.Millisecond)
	now = h.clock.Now()
	view := h.router.LivePools(now)
	if view.CompiledAt.UTC().Format(time.RFC3339) != "2026-12-09T20:00:00Z" {
		t.Errorf("CompiledAt = %v", view.CompiledAt)
	}
	if view.NextWake == nil || view.NextWake.UTC().Format(time.RFC3339) != "2026-12-09T21:59:45Z" {
		t.Errorf("NextWake = %v，期望 night 组开窗前 15 秒", view.NextWake)
	}
	if view.PollIntervalSec != 60 {
		t.Errorf("PollIntervalSec = %d，期望快照里的 60", view.PollIntervalSec)
	}
	if got := h.router.OpenRouterAPIKey(); got != "sk-or-test" {
		t.Errorf("OpenRouterAPIKey = %q，期望快照里的 sk-or-test", got)
	}
	aliases := make([]string, 0, len(view.Pools))
	groupIDs := make([]int64, 0, len(view.Pools))
	for _, pool := range view.Pools {
		aliases = append(aliases, pool.Alias)
		groupIDs = append(groupIDs, pool.GroupID)
	}
	if !slices.Equal(aliases, []string{"broken", "day", "night", "off"}) {
		t.Fatalf("Pools 的顺序 = %v，期望按别名升序", aliases)
	}
	if !slices.Equal(groupIDs, []int64{4, 1, 2, 3}) {
		t.Errorf("Pools 的 GroupID = %v，期望各路由组配置里的 ID [4 1 2 3]", groupIDs)
	}

	brokenPool, dayPool, nightPool, offPool := view.Pools[0], view.Pools[1], view.Pools[2], view.Pools[3]
	if brokenPool.ConfigError == "" || !strings.Contains(brokenPool.ConfigError, "price_mode") || len(brokenPool.Entries) != 0 {
		t.Errorf("broken 组 = %+v，期望带 price_mode 的配置错误且没有条目", brokenPool)
	}
	if offPool.Enabled || len(offPool.Entries) != 0 || len(offPool.Rejected) != 0 {
		t.Errorf("off 组 = %+v，期望停用且为空", offPool)
	}
	if nightPool.ScheduleActive || len(nightPool.Entries) != 1 || nightPool.Protocol != ProtocolResponses {
		t.Errorf("night 组 = %+v，期望不在时间窗内但列出 1 个候选", nightPool)
	}
	if !dayPool.Enabled || !dayPool.ScheduleActive || dayPool.PriceMode != openrouter.PriceModeStrict {
		t.Errorf("day 组 = %+v", dayPool)
	}
	if len(dayPool.Rejected) != 1 || dayPool.Rejected[0].ProviderTag != "over" || dayPool.Rejected[0].Reason != ReasonAboveRedLine {
		t.Errorf("day 组的淘汰记录 = %+v，期望 over 因 above_red_line 出池", dayPool.Rejected)
	}
	if len(dayPool.Entries) != 2 {
		t.Fatalf("day 组有 %d 个条目，期望 2", len(dayPool.Entries))
	}

	live, cooling := dayPool.Entries[0], dayPool.Entries[1]
	c := live.Candidate
	if live.Rank != 1 || c.ProviderTag != "cheap" || c.ModelID != modelA || c.Tier != 1 || c.Quantization != "fp16" || live.CoolingDown || live.CooldownReason != "" {
		t.Errorf("第一顺位 = %+v", live)
	}
	approx := func(name string, got, want float64) {
		t.Helper()
		if diff := got - want; diff > 1e-9 || diff < -1e-9 {
			t.Errorf("%s = %v，期望 %v", name, got, want)
		}
	}
	approx("RealPrompt1M", c.RealPrompt1M, 5)
	approx("RealCompletion1M", c.RealCompletion1M, 5)
	approx("WeightedDiscountRatio", c.WeightedDiscountRatio, 0.05)
	approx("MaxPrice.Prompt", c.MaxPrice.Prompt, 40)
	if c.ThroughputP90 == nil || *c.ThroughputP90 != 77 || c.LatencyP90Ms == nil || *c.LatencyP90Ms != 800 || c.Uptime == nil || *c.Uptime != 99 {
		t.Errorf("测速字段 = %v / %v / %v", c.ThroughputP90, c.LatencyP90Ms, c.Uptime)
	}
	wantClosing := 4*3600 + 30*60 - 15 - 4
	if live.ClosingInSec == nil || *live.ClosingInSec != wantClosing {
		t.Errorf("ClosingInSec = %v，期望 %d（20:00:04.5 距 00:29:45 的秒数向上取整）", live.ClosingInSec, wantClosing)
	}
	if cooling.Rank != 0 || cooling.Candidate.ProviderTag != "mid" || !cooling.CoolingDown || cooling.CooldownRemainingSec != 41 || cooling.CooldownReason != "ttft_timeout" {
		t.Errorf("冷却中的条目 = %+v，期望 mid、Rank 0、剩余 41 秒、原因 ttft_timeout", cooling)
	}
	if cooling.ClosingInSec != nil {
		t.Errorf("没有 overrides 的端点 ClosingInSec = %d，期望 nil", *cooling.ClosingInSec)
	}

	cooldowns := h.router.ListCooldowns(now)
	if len(cooldowns) != 1 || cooldowns[0].Key != keyOf(modelA, "mid", "fp8") || cooldowns[0].RemainingSec != 41 || cooldowns[0].Reason != "ttft_timeout" {
		t.Errorf("ListCooldowns = %+v", cooldowns)
	}
	if !h.router.IsCoolingDown(keyOf(modelA, "mid", "fp8")) {
		t.Error("IsCoolingDown(mid) 应为 true")
	}

	h.router.MarkCooldown(keyOf(modelA, "cheap", "fp16"), time.Minute, "upstream_5xx")
	if got := h.router.ActiveModels(h.clock.Now()); len(got) != 0 {
		t.Errorf("候选全部冷却时 ActiveModels = %+v，期望为空", got)
	}
	if !h.router.ClearCooldown(keyOf(modelA, "cheap", "fp16")) {
		t.Error("ClearCooldown(cheap) 应当返回 true")
	}
	if got := h.router.ActiveModels(h.clock.Now()); len(got) != 1 {
		t.Errorf("清除冷却后 ActiveModels = %+v，期望恢复 day", got)
	}

	h.clock.AdvanceTo(t, "2026-12-09T22:00:00Z")
	got := h.router.ActiveModels(h.clock.Now())
	want := []ActiveModel{{Alias: "day", Protocol: ProtocolBoth}, {Alias: "night", Protocol: ProtocolResponses}}
	if !slices.Equal(got, want) {
		t.Errorf("22:00 的 ActiveModels = %+v，期望 %+v", got, want)
	}

	empty := New(&stubSource{}, newStubFetcher(), WithClock(h.clock))
	if empty.ActiveModels(now) != nil || len(empty.LivePools(now).Pools) != 0 || empty.OpenRouterAPIKey() != "" {
		t.Error("没有快照时 ActiveModels、LivePools 和 OpenRouterAPIKey 应当为空")
	}
}

func TestGroupConfigValidate(t *testing.T) {
	valid := baseGroup("smart", ModelCandidate{modelA, 1})
	if err := valid.Validate(); err != nil {
		t.Fatalf("基准配置不合法: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*GroupConfig)
		want   string
	}{
		{"alias 为空", func(g *GroupConfig) { g.Alias = "  " }, "alias"},
		{"alias 超长", func(g *GroupConfig) { g.Alias = strings.Repeat("a", 129) }, "alias"},
		{"protocol 不认识", func(g *GroupConfig) { g.Protocol = "chat" }, "protocol"},
		{"price_mode 不认识", func(g *GroupConfig) { g.PriceMode = "cheapest" }, "price_mode"},
		{"baseline_prompt_1m 为 0", func(g *GroupConfig) { g.BaselinePrompt1M = 0 }, "baseline_prompt_1m"},
		{"baseline_completion_1m 为负", func(g *GroupConfig) { g.BaselineCompletion1M = -1 }, "baseline_completion_1m"},
		{"max_discount_ratio 为 0", func(g *GroupConfig) { g.MaxDiscountRatio = 0 }, "max_discount_ratio"},
		{"max_discount_ratio 超过 1", func(g *GroupConfig) { g.MaxDiscountRatio = 1.0001 }, "max_discount_ratio"},
		{"max_discount_ratio 为 1.5 倍原价", func(g *GroupConfig) { g.MaxDiscountRatio = 1.5 }, "max_discount_ratio"},
		{"max_discount_ratio 为 NaN", func(g *GroupConfig) { g.MaxDiscountRatio = math.NaN() }, "max_discount_ratio"},
		{"failover_ttft_ms 为 0", func(g *GroupConfig) { g.FailoverTTFTMs = 0 }, "failover_ttft_ms"},
		{"failover_ttft_ms 超过上限", func(g *GroupConfig) { g.FailoverTTFTMs = MaxFailoverTTFTMs + 1 }, "failover_ttft_ms"},
		{"failover_ttft_ms 会让 time.Duration 溢出", func(g *GroupConfig) { g.FailoverTTFTMs = math.MaxInt }, "failover_ttft_ms"},
		{"cooldown_sec 为负", func(g *GroupConfig) { g.CooldownSec = -1 }, "cooldown_sec"},
		{"cooldown_sec 超过上限", func(g *GroupConfig) { g.CooldownSec = MaxCooldownSec + 1 }, "cooldown_sec"},
		{"cooldown_sec 会让 time.Duration 溢出", func(g *GroupConfig) { g.CooldownSec = math.MaxInt }, "cooldown_sec"},
		{"没有候选模型", func(g *GroupConfig) { g.Models = nil }, "候选模型"},
		{"tier 为 0", func(g *GroupConfig) { g.Models = []ModelCandidate{{modelA, 0}} }, "tier"},
		{"模型 ID 不是 author/slug", func(g *GroupConfig) { g.Models = []ModelCandidate{{"alpha", 1}} }, "author/slug"},
		{"模型重复", func(g *GroupConfig) { g.Models = []ModelCandidate{{modelA, 1}, {modelA, 2}} }, "重复"},
		{"min_context_length 为负", func(g *GroupConfig) { g.Filters.MinContextLength = -1 }, "min_context_length"},
		{"min_uptime 为负", func(g *GroupConfig) { g.Filters.MinUptime = -1 }, "min_uptime"},
		{"min_uptime 为 NaN", func(g *GroupConfig) { g.Filters.MinUptime = math.NaN() }, "min_uptime"},
		{"min_uptime 为 +Inf", func(g *GroupConfig) { g.Filters.MinUptime = math.Inf(1) }, "min_uptime"},
		{"min_uptime 超过 100", func(g *GroupConfig) { g.Filters.MinUptime = 100.01 }, "min_uptime"},
		{"max_ttft_p90_ms 为负", func(g *GroupConfig) { g.Filters.MaxTTFTP90Ms = -1 }, "max_ttft_p90_ms"},
		{"max_ttft_p90_ms 为 NaN", func(g *GroupConfig) { g.Filters.MaxTTFTP90Ms = math.NaN() }, "max_ttft_p90_ms"},
		{"max_ttft_p90_ms 为 +Inf", func(g *GroupConfig) { g.Filters.MaxTTFTP90Ms = math.Inf(1) }, "max_ttft_p90_ms"},
		{"min_throughput_p90_tps 为负", func(g *GroupConfig) { g.Filters.MinThroughputP90TPS = -1 }, "min_throughput_p90_tps"},
		{"min_throughput_p90_tps 为 NaN", func(g *GroupConfig) { g.Filters.MinThroughputP90TPS = math.NaN() }, "min_throughput_p90_tps"},
		{"min_throughput_p90_tps 为 +Inf", func(g *GroupConfig) { g.Filters.MinThroughputP90TPS = math.Inf(1) }, "min_throughput_p90_tps"},
		{"grace_buffer_sec 为负", func(g *GroupConfig) { g.Schedule.GraceBufferSec = ptr(-1) }, "grace_buffer_sec"},
		{"grace_buffer_sec 为 3601", func(g *GroupConfig) { g.Schedule.GraceBufferSec = ptr(3601) }, "grace_buffer_sec"},
		{"valid_from 不早于 valid_until", func(g *GroupConfig) { g.Schedule.ValidFrom, g.Schedule.ValidUntil = ptr(int64(20)), ptr(int64(20)) }, "valid_from"},
		{"顶层窗口跨零点", func(g *GroupConfig) { g.Schedule.UTCStart, g.Schedule.UTCEnd = ptr(2200), ptr(200) }, "windows"},
		{"子窗口是空集", func(g *GroupConfig) {
			g.Schedule.Windows = []ScheduleWindow{{UTCStart: ptr(900), UTCEnd: ptr(900)}}
		}, "windows[0]"},
		{"星期无法识别", func(g *GroupConfig) { g.Schedule.UTCDays = []string{"someday"} }, "someday"},
		{"HHMM 越界", func(g *GroupConfig) { g.Schedule.UTCEnd = ptr(1261) }, "1261"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := valid
			tc.mutate(&g)
			err := g.Validate()
			if err == nil {
				t.Fatal("没有返回错误")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("错误 = %q，期望提到 %q", err, tc.want)
			}
			if !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("错误 = %q，期望满足 errors.Is(err, ErrInvalidConfig)", err)
			}
		})
	}

	lower := valid
	lower.FailoverTTFTMs, lower.CooldownSec = 1, 0
	lower.Schedule = Schedule{UTCStart: ptr(2200), UTCEnd: ptr(0), GraceBufferSec: ptr(0)}
	upper := valid
	upper.MaxDiscountRatio, upper.FailoverTTFTMs, upper.CooldownSec = 1.0, 600_000, 86400
	upper.Filters.MinUptime = 100
	upper.Schedule = Schedule{GraceBufferSec: ptr(3600)}
	for name, edge := range map[string]GroupConfig{"下界": lower, "上界": upper} {
		if err := edge.Validate(); err != nil {
			t.Errorf("%s的边界值配置被拒绝: %v", name, err)
		}
	}
}

func TestGlobalConfigValidate(t *testing.T) {
	if err := baseGlobal().Validate(); err != nil {
		t.Fatalf("基准设置不合法: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*GlobalConfig)
		want   string
	}{
		{"fee_multiplier 为 0", func(g *GlobalConfig) { g.FeeMultiplier = 0 }, "fee_multiplier"},
		{"fee_multiplier 为负", func(g *GlobalConfig) { g.FeeMultiplier = -1.055 }, "fee_multiplier"},
		{"fee_multiplier 低于下限", func(g *GlobalConfig) { g.FeeMultiplier = 0.0099 }, "fee_multiplier"},
		{"fee_multiplier 高于上限", func(g *GlobalConfig) { g.FeeMultiplier = 100.01 }, "fee_multiplier"},
		{"fee_multiplier 小到让 K_in 溢出", func(g *GlobalConfig) { g.FeeMultiplier = math.SmallestNonzeroFloat64 }, "fee_multiplier"},
		{"fee_multiplier 为 +Inf", func(g *GlobalConfig) { g.FeeMultiplier = math.Inf(1) }, "fee_multiplier"},
		{"fee_multiplier 为 NaN", func(g *GlobalConfig) { g.FeeMultiplier = math.NaN() }, "fee_multiplier"},
		{"poll_interval_sec 小于 5", func(g *GlobalConfig) { g.PollIntervalSec = 4 }, "poll_interval_sec"},
		{"poll_interval_sec 超过上限", func(g *GlobalConfig) { g.PollIntervalSec = MaxPollIntervalSec + 1 }, "poll_interval_sec"},
		{"poll_interval_sec 会让 time.Duration 溢出", func(g *GlobalConfig) { g.PollIntervalSec = math.MaxInt }, "poll_interval_sec"},
		{"sticky_ttl_sec 为负", func(g *GlobalConfig) { g.StickyTTLSec = -1 }, "sticky_ttl_sec"},
		{"sticky_ttl_sec 超过上限", func(g *GlobalConfig) { g.StickyTTLSec = MaxStickyTTLSec + 1 }, "sticky_ttl_sec"},
		{"sticky_ttl_sec 会让 time.Duration 溢出", func(g *GlobalConfig) { g.StickyTTLSec = math.MaxInt }, "sticky_ttl_sec"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := baseGlobal()
			tc.mutate(&g)
			if err := g.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) || !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("错误 = %v，期望是提到 %s 的 ErrInvalidConfig", err, tc.want)
			}
		})
	}
	lower, upper := baseGlobal(), baseGlobal()
	lower.FeeMultiplier, lower.PollIntervalSec, lower.StickyTTLSec = 0.01, 5, 0
	upper.FeeMultiplier, upper.PollIntervalSec, upper.StickyTTLSec = 100, 86400, 604800
	for name, edge := range map[string]GlobalConfig{"下界": lower, "上界": upper} {
		if err := edge.Validate(); err != nil {
			t.Errorf("%s的边界值设置被拒绝: %v", name, err)
		}
	}
}

func TestOutOfRangeDurationsNeverReachTimersOrSticky(t *testing.T) {
	global := baseGlobal()
	global.PollIntervalSec, global.StickyTTLSec = math.MaxInt, 18446744074
	h := newHarness(t, start, global, baseGroup("smart", ModelCandidate{modelA, 1}))
	h.fetcher.set(modelA, flat("p100", "fp16", 100))

	if err := h.router.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if delays := h.clock.Delays(); !slices.Equal(delays, []time.Duration{defaultPollInterval}) {
		t.Fatalf("定时器延迟 = %v，期望越界的 poll_interval_sec 退回默认的 %v", delays, defaultPollInterval)
	}
	h.clock.Advance(t, 3*defaultPollInterval)
	if calls := h.fetcher.totalCalls(); calls != 4 {
		t.Errorf("3 个默认轮询周期后拉取 %d 次，期望 4", calls)
	}
	h.router.BindSession("smart", "sess-1", keyOf(modelA, "p100", "fp16"))
	if n := h.router.sticky.Len(); n != 0 {
		t.Errorf("越界的 sticky_ttl_sec 写入了 %d 条 Sticky 记录，期望不写", n)
	}
}

func TestInvalidGlobalConfigClosesEveryGroup(t *testing.T) {
	global := baseGlobal()
	global.FeeMultiplier = 0
	h := newHarness(t, start, global, baseGroup("smart", ModelCandidate{modelA, 1}))
	h.fetcher.set(modelA, flat("p100", "fp16", 100))
	h.refresh()

	pool := h.router.LivePools(h.clock.Now()).Pools[0]
	if !strings.Contains(pool.ConfigError, "fee_multiplier") || len(pool.Entries) != 0 {
		t.Errorf("fee_multiplier 不合法时 pool = %+v，期望配置错误且没有候选", pool)
	}
	if got := h.router.ActiveModels(h.clock.Now()); len(got) != 0 {
		t.Errorf("ActiveModels = %+v，期望为空", got)
	}
}
