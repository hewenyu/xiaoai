package router

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hewenyu/xiaoai/internal/openrouter"
)

func scheduledGroup(alias string, schedule Schedule) GroupConfig {
	group := baseGroup(alias, ModelCandidate{modelA, 1})
	group.Schedule = schedule
	return group
}

func compileTimes(h *harness, until string) []string {
	h.t.Helper()
	var times []string
	last := h.router.Snapshot()
	for end := mustTime(until); h.clock.Now().Before(end); {
		h.clock.Advance(h.t, time.Second)
		if snap := h.router.Snapshot(); snap != last {
			times = append(times, snap.CompiledAt().UTC().Format(time.RFC3339))
			last = snap
		}
	}
	return times
}

func TestBoundaryTimerFiresOncePerWakePoint(t *testing.T) {
	h := newHarness(t, "2026-12-09T08:00:00Z", baseGlobal(),
		scheduledGroup("office-hours", Schedule{UTCStart: ptr(900), UTCEnd: ptr(1700)}))
	h.fetcher.set(modelA, flat("p100", "fp16", 100))
	h.refresh()

	got := compileTimes(h, "2026-12-10T09:30:00Z")
	want := []string{
		"2026-12-09T08:59:45Z", "2026-12-09T09:00:00Z",
		"2026-12-09T16:59:45Z", "2026-12-09T17:00:00Z",
		"2026-12-10T08:59:45Z", "2026-12-10T09:00:00Z",
	}
	if !slices.Equal(got, want) {
		t.Errorf("重编译时刻 = %v，期望 %v", got, want)
	}
	if fired := h.clock.Fired(); fired != len(want) {
		t.Errorf("定时器触发 %d 次，期望等于唤醒点个数 %d", fired, len(want))
	}
	for _, delay := range h.clock.Delays() {
		if delay <= 0 {
			t.Errorf("出现了延迟为 %v 的定时器", delay)
		}
	}
	if calls := h.fetcher.totalCalls(); calls != 1 {
		t.Errorf("边界唤醒期间 /endpoints 被拉取 %d 次，期望只有 Refresh 的 1 次", calls)
	}
	if active := h.clock.ActiveTimers(); active != 1 {
		t.Errorf("还有 %d 个定时器在等待，期望只有 1 个", active)
	}
}

func TestNextWakeIsStrictlyAfterNow(t *testing.T) {
	cases := []struct {
		name string
		now  string
		want string
	}{
		{"now 远早于边界", "2026-12-09T08:00:00Z", "2026-12-09T08:59:45Z"},
		{"now 等于 T_b - G", "2026-12-09T08:59:45Z", "2026-12-09T09:00:00Z"},
		{"now 在 [T_b - G, T_b) 内", "2026-12-09T08:59:50Z", "2026-12-09T09:00:00Z"},
		{"now 距 T_b 一秒", "2026-12-09T08:59:59Z", "2026-12-09T09:00:00Z"},
		{"now 等于 T_b", "2026-12-09T09:00:00Z", "2026-12-09T16:59:45Z"},
		{"now 等于关窗的 T_b - G", "2026-12-09T16:59:45Z", "2026-12-09T17:00:00Z"},
		{"now 等于关窗的 T_b", "2026-12-09T17:00:00Z", "2026-12-10T08:59:45Z"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.now, baseGlobal(),
				scheduledGroup("office-hours", Schedule{UTCStart: ptr(900), UTCEnd: ptr(1700)}))
			h.fetcher.set(modelA, flat("p100", "fp16", 100))
			h.refresh()

			wake, ok := h.router.Snapshot().NextWake()
			if !ok {
				t.Fatal("没有下一个唤醒点")
			}
			if !wake.After(mustTime(tc.now)) {
				t.Fatalf("下一个唤醒点 %v 不晚于 now %s", wake, tc.now)
			}
			if got := wake.UTC().Format(time.RFC3339); got != tc.want {
				t.Errorf("下一个唤醒点 = %s，期望 %s", got, tc.want)
			}
			h.clock.Advance(t, 0)
			if fired := h.clock.Fired(); fired != 0 {
				t.Errorf("时钟没有前进，定时器却触发了 %d 次", fired)
			}
		})
	}
}

func TestGraceBufferSecControlsEarlyWake(t *testing.T) {
	h := newHarness(t, "2026-12-09T08:00:00Z", baseGlobal(),
		scheduledGroup("office-hours", Schedule{UTCStart: ptr(900), UTCEnd: ptr(1700), GraceBufferSec: ptr(40)}))
	h.fetcher.set(modelA, flat("p100", "fp16", 100))
	h.refresh()

	got := compileTimes(h, "2026-12-09T18:00:00Z")
	want := []string{
		"2026-12-09T08:59:20Z", "2026-12-09T09:00:00Z",
		"2026-12-09T16:59:20Z", "2026-12-09T17:00:00Z",
	}
	if !slices.Equal(got, want) {
		t.Errorf("重编译时刻 = %v，期望 %v", got, want)
	}
}

func TestZeroGraceCollapsesWakePoints(t *testing.T) {
	h := newHarness(t, "2026-12-09T08:00:00Z", baseGlobal(),
		scheduledGroup("office-hours", Schedule{UTCStart: ptr(900), UTCEnd: ptr(1700), GraceBufferSec: ptr(0)}))
	h.fetcher.set(modelA, flat("p100", "fp16", 100))
	h.refresh()

	got := compileTimes(h, "2026-12-09T18:00:00Z")
	want := []string{"2026-12-09T09:00:00Z", "2026-12-09T17:00:00Z"}
	if !slices.Equal(got, want) {
		t.Errorf("重编译时刻 = %v，期望 %v", got, want)
	}
}

func TestRuleWindowClosesGraceBufferEarly(t *testing.T) {
	h := newHarness(t, "2026-12-09T08:00:00Z", baseGlobal(),
		scheduledGroup("office-hours", Schedule{UTCStart: ptr(900), UTCEnd: ptr(1700)}))
	h.fetcher.set(modelA, flat("p100", "fp16", 100))
	h.refresh()

	steps := []struct {
		at     string
		active bool
	}{
		{"2026-12-09T08:59:59Z", false},
		{"2026-12-09T09:00:00Z", true},
		{"2026-12-09T16:59:44Z", true},
		{"2026-12-09T16:59:45Z", false},
		{"2026-12-09T16:59:50Z", false},
		{"2026-12-09T17:00:00Z", false},
		{"2026-12-10T09:00:00Z", true},
	}
	for _, step := range steps {
		h.clock.AdvanceTo(t, step.at)
		_, err := h.router.SelectCandidates(RouteRequest{Model: "office-hours", Protocol: ProtocolMessages})
		if step.active && err != nil {
			t.Errorf("%s 应当可选路，得到 %v", step.at, err)
		}
		if !step.active && !errors.Is(err, ErrOutsideSchedule) {
			t.Errorf("%s 的错误 = %v，期望 ErrOutsideSchedule", step.at, err)
		}
		active := h.router.ActiveModels(h.clock.Now())
		if got := len(active) == 1; got != step.active {
			t.Errorf("%s 的 ActiveModels = %v，期望 active=%v", step.at, active, step.active)
		}
	}
}

func TestScheduleValidityAndSubWindows(t *testing.T) {
	from, until := mustTime("2026-12-09T10:00:30Z").Unix(), mustTime("2026-12-11T10:00:30Z").Unix()
	cases := []struct {
		name     string
		schedule Schedule
		active   []string
		inactive []string
	}{
		{
			name:     "valid_from 与 valid_until",
			schedule: Schedule{ValidFrom: &from, ValidUntil: &until},
			active:   []string{"2026-12-09T10:00:30Z", "2026-12-10T00:00:00Z", "2026-12-11T10:00:14Z"},
			inactive: []string{"2026-12-09T10:00:29Z", "2026-12-11T10:00:15Z", "2026-12-11T10:00:30Z", "2026-12-12T00:00:00Z"},
		},
		{
			name:     "只有 utc_days",
			schedule: Schedule{UTCDays: []string{"saturday", "Sun"}},
			active:   []string{"2026-12-12T00:00:00Z", "2026-12-13T12:00:00Z", "2026-12-13T23:59:44Z"},
			inactive: []string{"2026-12-11T23:59:59Z", "2026-12-13T23:59:45Z", "2026-12-14T00:00:00Z"},
		},
		{
			name: "跨零点拆成的两个子窗口，任一命中即生效",
			schedule: Schedule{Windows: []ScheduleWindow{
				{UTCDays: []string{"wednesday"}, UTCStart: ptr(2200), UTCEnd: ptr(0)},
				{UTCDays: []string{"thursday"}, UTCStart: ptr(0), UTCEnd: ptr(200)},
			}},
			active:   []string{"2026-12-09T22:00:00Z", "2026-12-09T23:59:50Z", "2026-12-10T00:00:00Z", "2026-12-10T01:59:44Z"},
			inactive: []string{"2026-12-09T21:59:59Z", "2026-12-10T01:59:45Z", "2026-12-10T02:00:00Z", "2026-12-10T22:30:00Z", "2026-12-09T01:00:00Z"},
		},
		{
			name: "顶层窗口与子窗口取 AND",
			schedule: Schedule{
				UTCDays: []string{"wednesday"},
				Windows: []ScheduleWindow{{UTCStart: ptr(900), UTCEnd: ptr(1200)}, {UTCStart: ptr(1400), UTCEnd: ptr(1500)}},
			},
			active:   []string{"2026-12-09T09:00:00Z", "2026-12-09T14:30:00Z"},
			inactive: []string{"2026-12-09T13:00:00Z", "2026-12-10T09:00:00Z"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, "2026-12-08T00:00:00Z", baseGlobal(), scheduledGroup("timed", tc.schedule))
			h.fetcher.set(modelA, flat("p100", "fp16", 100))
			h.refresh()
			check := func(at string, want bool) {
				h.clock.Set(at)
				_, err := h.router.SelectCandidates(RouteRequest{Model: "timed", Protocol: ProtocolMessages})
				if want && err != nil {
					t.Errorf("%s 应当生效，得到 %v", at, err)
				}
				if !want && !errors.Is(err, ErrOutsideSchedule) {
					t.Errorf("%s 的错误 = %v，期望 ErrOutsideSchedule", at, err)
				}
			}
			for _, at := range tc.active {
				check(at, true)
			}
			for _, at := range tc.inactive {
				check(at, false)
			}
		})
	}
}

func TestValidityEdgesProduceWakePoints(t *testing.T) {
	from, until := mustTime("2026-12-09T10:00:30Z").Unix(), mustTime("2026-12-09T11:00:30Z").Unix()
	h := newHarness(t, "2026-12-09T09:00:00Z", baseGlobal(),
		scheduledGroup("timed", Schedule{ValidFrom: &from, ValidUntil: &until}))
	h.fetcher.set(modelA, flat("p100", "fp16", 100))
	h.refresh()

	got := compileTimes(h, "2026-12-09T13:00:00Z")
	want := []string{
		"2026-12-09T10:00:15Z", "2026-12-09T10:00:30Z",
		"2026-12-09T11:00:15Z", "2026-12-09T11:00:30Z",
	}
	if !slices.Equal(got, want) {
		t.Errorf("重编译时刻 = %v，期望 %v", got, want)
	}
	if _, ok := h.router.Snapshot().NextWake(); ok {
		t.Error("有效期结束后不应再有唤醒点")
	}
	if active := h.clock.ActiveTimers(); active != 0 {
		t.Errorf("有效期结束后还有 %d 个定时器", active)
	}
}

func TestPriceWindowBoundariesRecompileSnapshot(t *testing.T) {
	h := newHarness(t, "2026-12-09T20:00:00Z", baseGlobal(), baseGroup("smart", ModelCandidate{modelA, 1}))
	h.fetcher.set(modelA,
		endpoint("night-owl", "fp16", 80, 80, withOverrides(openrouter.PricingOverride{
			Prompt: ptr(perToken(10)), Completion: ptr(perToken(10)), UTCStart: ptr(1630), UTCEnd: ptr(30),
		})),
		flat("steady", "fp16", 150),
	)
	h.refresh()

	steps := []struct {
		at   string
		want []string
	}{
		{"2026-12-09T20:00:00Z", []string{"night-owl", "steady"}},
		{"2026-12-10T00:29:44Z", []string{"night-owl", "steady"}},
		{"2026-12-10T00:29:45Z", []string{"steady"}},
		{"2026-12-10T00:30:00Z", []string{"steady"}},
		{"2026-12-10T16:29:59Z", []string{"steady"}},
		{"2026-12-10T16:30:00Z", []string{"night-owl", "steady"}},
	}
	for _, step := range steps {
		h.clock.AdvanceTo(t, step.at)
		if got := h.selectTags(RouteRequest{Model: "smart"}); !slices.Equal(got, step.want) {
			t.Errorf("%s 的升舱顺序 = %v，期望 %v", step.at, got, step.want)
		}
	}
	if calls := h.fetcher.totalCalls(); calls != 1 {
		t.Errorf("价格边界唤醒期间 /endpoints 被拉取 %d 次，期望 1", calls)
	}

	view := h.router.LivePools(h.clock.Now())
	rejected := view.Pools[0].Rejected
	if len(rejected) != 0 {
		t.Errorf("16:30 之后不应有淘汰记录，得到 %+v", rejected)
	}
	h.clock.AdvanceTo(t, "2026-12-11T00:29:45Z")
	rejected = h.router.LivePools(h.clock.Now()).Pools[0].Rejected
	if len(rejected) != 1 || rejected[0].ProviderTag != "night-owl" || rejected[0].Reason != ReasonAboveRedLine {
		t.Errorf("提前关窗后的淘汰记录 = %+v，期望 night-owl 因 above_red_line 出池", rejected)
	}
}

func TestRefreshRearmsBoundaryTimerWithoutLeaking(t *testing.T) {
	h := newHarness(t, "2026-12-09T08:00:00Z", baseGlobal(),
		scheduledGroup("office-hours", Schedule{UTCStart: ptr(900), UTCEnd: ptr(1700)}))
	h.fetcher.set(modelA, flat("p100", "fp16", 100))
	for range 5 {
		h.refresh()
	}
	if active := h.clock.ActiveTimers(); active != 1 {
		t.Fatalf("5 次 Refresh 后有 %d 个定时器在等待，期望 1", active)
	}
	h.clock.AdvanceTo(t, "2026-12-09T09:00:00Z")
	if fired := h.clock.Fired(); fired != 2 {
		t.Errorf("到 09:00 定时器触发 %d 次，期望 2", fired)
	}

	h.router.Close()
	if active := h.clock.ActiveTimers(); active != 0 {
		t.Errorf("Close 之后还有 %d 个定时器", active)
	}
	h.clock.AdvanceTo(t, "2026-12-10T09:00:00Z")
	if fired := h.clock.Fired(); fired != 2 {
		t.Errorf("Close 之后定时器又触发了，累计 %d 次", fired)
	}
	if err := h.router.Refresh(context.Background()); err == nil {
		t.Error("Close 之后 Refresh 应当返回错误")
	}
}

func TestStartPollsOnInterval(t *testing.T) {
	global := baseGlobal()
	global.PollIntervalSec = 30
	h := newHarness(t, start, global, baseGroup("smart", ModelCandidate{modelA, 1}))
	h.fetcher.set(modelA, flat("p100", "fp16", 100))

	if err := h.router.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := h.router.Start(context.Background()); err == nil {
		t.Error("重复 Start 应当返回错误")
	}
	if calls := h.fetcher.totalCalls(); calls != 1 {
		t.Fatalf("Start 之后拉取 %d 次，期望 1", calls)
	}
	h.clock.Advance(t, 29*time.Second)
	if calls := h.fetcher.totalCalls(); calls != 1 {
		t.Errorf("29 秒时拉取 %d 次，期望 1", calls)
	}
	h.clock.Advance(t, time.Second)
	if calls := h.fetcher.totalCalls(); calls != 2 {
		t.Errorf("30 秒时拉取 %d 次，期望 2", calls)
	}

	h.source.update(func(s *stubSource) { s.global.PollIntervalSec = 10 })
	h.clock.Advance(t, 30*time.Second)
	if calls := h.fetcher.totalCalls(); calls != 3 {
		t.Errorf("60 秒时拉取 %d 次，期望 3", calls)
	}
	h.clock.Advance(t, 20*time.Second)
	if calls := h.fetcher.totalCalls(); calls != 5 {
		t.Errorf("轮询间隔改成 10 秒后再过 20 秒，拉取 %d 次，期望 5", calls)
	}

	h.router.Close()
	h.clock.Advance(t, time.Hour)
	if calls := h.fetcher.totalCalls(); calls != 5 {
		t.Errorf("Close 之后还在轮询，累计拉取 %d 次", calls)
	}
}

func TestRefreshKeepsLastEndpointsWhenOneModelFails(t *testing.T) {
	h := newHarness(t, start, baseGlobal(), baseGroup("smart", ModelCandidate{modelA, 1}, ModelCandidate{modelB, 1}))
	h.fetcher.set(modelA, flat("a-old", "fp16", 100))
	h.fetcher.set(modelB, flat("b-old", "fp16", 120))
	h.refresh()
	assertTags(t, h.selectTags(RouteRequest{Model: "smart"}), "a-old", "b-old")

	h.fetcher.set(modelA, flat("a-new", "fp16", 90))
	h.fetcher.fail(modelB, errors.New("upstream 502"))
	h.clock.Advance(t, time.Minute)
	err := h.router.Refresh(context.Background())
	if err == nil || !strings.Contains(err.Error(), "upstream 502") {
		t.Fatalf("Refresh 的错误 = %v，期望带上失败模型的原因", err)
	}
	assertTags(t, h.selectTags(RouteRequest{Model: "smart"}), "a-new", "b-old")

	pool := h.router.LivePools(h.clock.Now()).Pools[0]
	if len(pool.FetchErrors) != 1 || pool.FetchErrors[0].ModelID != modelB || !strings.Contains(pool.FetchErrors[0].Error, "upstream 502") {
		t.Errorf("FetchErrors = %+v，期望记录 %s 的失败", pool.FetchErrors, modelB)
	}

	h.fetcher.fail(modelB, nil)
	h.fetcher.set(modelB, flat("b-new", "fp16", 130))
	h.refresh()
	assertTags(t, h.selectTags(RouteRequest{Model: "smart"}), "a-new", "b-new")
	if pool := h.router.LivePools(h.clock.Now()).Pools[0]; len(pool.FetchErrors) != 0 {
		t.Errorf("恢复后 FetchErrors = %+v，期望为空", pool.FetchErrors)
	}
}

func TestRefreshKeepsSnapshotWhenConfigSourceFails(t *testing.T) {
	h := newHarness(t, start, baseGlobal(), baseGroup("smart", ModelCandidate{modelA, 1}))
	h.fetcher.set(modelA, flat("p100", "fp16", 100))
	h.refresh()
	before := h.router.Snapshot()

	h.source.update(func(s *stubSource) { s.err = errors.New("database is locked") })
	err := h.router.Refresh(context.Background())
	if err == nil || !strings.Contains(err.Error(), "database is locked") {
		t.Fatalf("Refresh 的错误 = %v，期望包住配置源的错误", err)
	}
	if h.router.Snapshot() != before {
		t.Error("配置加载失败时快照被替换了")
	}
	if calls := h.fetcher.totalCalls(); calls != 1 {
		t.Errorf("配置加载失败后仍拉取了 /endpoints，共 %d 次", calls)
	}
	assertTags(t, h.selectTags(RouteRequest{Model: "smart"}), "p100")
}

func TestRefreshFetchesEachModelOnceWithConfiguredKey(t *testing.T) {
	second := baseGroup("second", ModelCandidate{modelA, 2}, ModelCandidate{modelB, 1})
	second.ID = 2
	disabled := baseGroup("disabled", ModelCandidate{"acme/gamma", 1})
	disabled.ID, disabled.Enabled = 3, false
	h := newHarness(t, start, baseGlobal(), baseGroup("first", ModelCandidate{modelA, 1}), second, disabled)
	h.fetcher.set(modelA, flat("a", "fp16", 100))
	h.fetcher.set(modelB, flat("b", "fp16", 100))
	h.refresh()

	if h.fetcher.calls[modelA] != 1 || h.fetcher.calls[modelB] != 1 {
		t.Errorf("拉取次数 = %v，期望两个组共用的模型各拉取 1 次", h.fetcher.calls)
	}
	if n := h.fetcher.calls["acme/gamma"]; n != 0 {
		t.Errorf("停用路由组的模型被拉取了 %d 次", n)
	}
	for _, key := range h.fetcher.keys {
		if key != "sk-or-test" {
			t.Errorf("拉取时用的密钥 = %q，期望设置里的 sk-or-test", key)
		}
	}

	first, err := h.router.SelectCandidates(RouteRequest{Model: "first", Protocol: ProtocolMessages})
	if err != nil {
		t.Fatalf("SelectCandidates(first): %v", err)
	}
	if first.Candidates[0].Tier != 1 {
		t.Errorf("first 组里 %s 的 Tier = %d，期望 1", modelA, first.Candidates[0].Tier)
	}
	assertTags(t, h.selectTags(RouteRequest{Model: "second"}), "a", "b")
}

func TestConcurrentReadsDuringRecompile(t *testing.T) {
	global := baseGlobal()
	global.AllowNullTelemetry = true
	h := newHarness(t, start, global, baseGroup("smart", ModelCandidate{modelA, 1}, ModelCandidate{modelB, 2}))
	h.fetcher.set(modelA, flat("a1", "fp16", 100), flat("a2", "fp8", 103), flat("a3", "fp4", 120, withoutTelemetry()))
	h.fetcher.set(modelB, flat("b1", "fp32", 104), flat("b2", "fp16", 140))
	h.refresh()

	const readers, rounds = 8, 200
	var wg sync.WaitGroup
	failures := make(chan string, readers+2)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range rounds {
			if err := h.router.Refresh(context.Background()); err != nil {
				failures <- "Refresh: " + err.Error()
				return
			}
			h.router.MarkCooldown(keyOf(modelA, "a2", "fp8"), time.Duration(i%3)*time.Second)
			h.router.ClearCooldown(keyOf(modelA, "a2", "fp8"))
		}
	}()
	for reader := range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			session := strings.Repeat("s", reader+1)
			for i := range rounds {
				selection, err := h.router.SelectCandidates(RouteRequest{Model: "smart", Protocol: ProtocolMessages, SessionID: session})
				if err != nil {
					failures <- "SelectCandidates: " + err.Error()
					return
				}
				if n := len(selection.Candidates); n < 4 || n > 5 {
					failures <- "SelectCandidates 返回的候选数不对"
					return
				}
				h.router.BindSession("smart", session, selection.Candidates[i%len(selection.Candidates)].Key)
				h.router.AppendLog(AuditEntry{GroupAlias: "smart", SessionID: session, Attempts: i})
				now := h.clock.Now()
				if view := h.router.LivePools(now); len(view.Pools) != 1 || len(view.Pools[0].Entries) != 5 {
					failures <- "LivePools 返回的条目数不对"
					return
				}
				if active := h.router.ActiveModels(now); len(active) != 1 || active[0].Alias != "smart" {
					failures <- "ActiveModels 没有返回 smart"
					return
				}
				h.router.ListLogs()
				h.router.ListCooldowns(now)
			}
		}()
	}
	wg.Wait()
	close(failures)
	for failure := range failures {
		t.Error(failure)
	}
}

func TestPollReportsRefreshErrorsToHandler(t *testing.T) {
	clock := newFakeClock(start)
	source := &stubSource{global: baseGlobal(), groups: []GroupConfig{baseGroup("smart", ModelCandidate{modelA, 1})}}
	fetcher := newStubFetcher()
	fetcher.set(modelA, flat("p100", "fp16", 100))
	var reported []string
	r := New(source, fetcher, WithClock(clock), WithRefreshErrorHandler(func(err error) {
		reported = append(reported, err.Error())
	}))
	t.Cleanup(r.Close)

	if err := r.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	clock.Advance(t, time.Minute)
	if len(reported) != 0 {
		t.Fatalf("成功的轮询不应上报错误，得到 %v", reported)
	}

	source.update(func(s *stubSource) { s.err = errors.New("disk I/O error") })
	clock.Advance(t, time.Minute)
	fetcher.fail(modelA, errors.New("upstream 502"))
	source.update(func(s *stubSource) { s.err = nil })
	clock.Advance(t, time.Minute)

	if len(reported) != 2 || !strings.Contains(reported[0], "disk I/O error") || !strings.Contains(reported[1], "upstream 502") {
		t.Errorf("上报的错误 = %v，期望依次是配置源错误和拉取错误", reported)
	}
	if _, err := r.SelectCandidates(RouteRequest{Model: "smart", Protocol: ProtocolMessages}); err != nil {
		t.Errorf("轮询出错后仍应沿用上一轮的快照，得到 %v", err)
	}
}
