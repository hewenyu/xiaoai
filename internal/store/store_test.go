package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hewenyu/xiaoai/internal/openrouter"
	"github.com/hewenyu/xiaoai/internal/router"
)

var ctx = context.Background()

func ptr[T any](v T) *T { return &v }

type tickingClock struct{ unix atomic.Int64 }

func (c *tickingClock) now() time.Time { return time.Unix(c.unix.Load(), 0) }

func openTemp(t *testing.T) (*Store, *tickingClock, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "arbiter.db")
	clock := &tickingClock{}
	clock.unix.Store(1_800_000_000)
	s, err := Open(ctx, path, WithNow(clock.now))
	if err != nil {
		t.Fatalf("Open(%s): %v", path, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, clock, path
}

func sampleGroup(alias string) router.GroupConfig {
	return router.GroupConfig{
		Alias:                alias,
		Protocol:             router.ProtocolBoth,
		Enabled:              true,
		BaselinePrompt1M:     3,
		BaselineCompletion1M: 15,
		MaxDiscountRatio:     0.5,
		PriceMode:            openrouter.PriceModeBlended,
		FailoverTTFTMs:       2500,
		CooldownSec:          90,
		Models: []router.ModelCandidate{
			{ModelID: "deepseek/deepseek-v3.2", Tier: 1},
			{ModelID: "moonshotai/kimi-k2", Tier: 2},
		},
		Filters: router.Filters{
			MinContextLength:     64000,
			AllowedQuantizations: []string{"fp8", "fp16", "unknown"},
			ToolsQuantizations:   []string{"fp16"},
			MinUptime:            95,
			MaxTTFTP90Ms:         2500,
			MinThroughputP90TPS:  30,
		},
		Schedule: router.Schedule{
			ValidFrom:      ptr(int64(1_800_000_000)),
			ValidUntil:     ptr(int64(1_900_000_000)),
			GraceBufferSec: ptr(20),
			UTCDays:        []string{"saturday", "sunday"},
			Windows: []router.ScheduleWindow{
				{UTCDays: []string{"saturday"}, UTCStart: ptr(2200), UTCEnd: ptr(0)},
				{UTCDays: []string{"sunday"}, UTCStart: ptr(0), UTCEnd: ptr(200)},
			},
		},
		BlockedProviders: []string{"deepinfra"},
	}
}

func mustCreate(t *testing.T, s *Store, cfg router.GroupConfig) RoutingGroup {
	t.Helper()
	group, err := s.CreateGroup(ctx, cfg)
	if err != nil {
		t.Fatalf("CreateGroup(%s): %v", cfg.Alias, err)
	}
	return group
}

func pragmaText(t *testing.T, s *Store, pragma string) string {
	t.Helper()
	var value string
	if err := s.db.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&value); err != nil {
		t.Fatalf("PRAGMA %s: %v", pragma, err)
	}
	return value
}

func rowCount(t *testing.T, s *Store, query string) int {
	t.Helper()
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func TestOpenFixesConnectionPragmas(t *testing.T) {
	s, _, path := openTemp(t)
	mustCreate(t, s, sampleGroup("smart"))

	if got := pragmaText(t, s, "journal_mode"); got != "wal" {
		t.Errorf("PRAGMA journal_mode = %q，期望 wal", got)
	}
	if got := pragmaText(t, s, "foreign_keys"); got != "0" {
		t.Errorf("PRAGMA foreign_keys = %q，期望 0", got)
	}
	if got := pragmaText(t, s, "synchronous"); got != "1" {
		t.Errorf("PRAGMA synchronous = %q，期望 1（NORMAL）", got)
	}
	if got := pragmaText(t, s, "busy_timeout"); got != "5000" {
		t.Errorf("PRAGMA busy_timeout = %q，期望 5000", got)
	}
	for _, table := range []string{"routing_groups", "settings"} {
		if n := rowCount(t, s, "PRAGMA foreign_key_list("+table+")"); n != 0 {
			t.Errorf("PRAGMA foreign_key_list(%s) 返回 %d 行，期望 0", table, n)
		}
	}
	if got := s.db.Stats().MaxOpenConnections; got != 1 {
		t.Errorf("MaxOpenConnections = %d，期望 1", got)
	}
	if _, err := os.Stat(path + "-wal"); err != nil {
		t.Errorf("没有找到 WAL 文件: %v", err)
	}
}

func TestSchemaMatchesContract(t *testing.T) {
	s, _, _ := openTemp(t)

	columns := func(table string) []string {
		rows, err := s.db.QueryContext(ctx, "SELECT name FROM pragma_table_info(?) ORDER BY cid", table)
		if err != nil {
			t.Fatalf("读取 %s 的列: %v", table, err)
		}
		defer rows.Close()
		var names []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			names = append(names, name)
		}
		return names
	}
	if got, want := columns("settings"), []string{"key", "value", "updated_at"}; !slices.Equal(got, want) {
		t.Errorf("settings 的列 = %v，期望 %v", got, want)
	}
	wantGroupColumns := []string{
		"id", "alias", "protocol", "enabled", "baseline_prompt_1m", "baseline_completion_1m",
		"max_discount_ratio", "price_mode", "failover_ttft_ms", "cooldown_sec",
		"models_json", "filters_json", "schedule_json", "blocked_providers_json", "updated_at",
	}
	if got := columns("routing_groups"); !slices.Equal(got, wantGroupColumns) {
		t.Errorf("routing_groups 的列 = %v，期望 %v", got, wantGroupColumns)
	}
	var indexed string
	err := s.db.QueryRowContext(ctx,
		"SELECT name FROM pragma_index_info('idx_routing_groups_enabled')").Scan(&indexed)
	if err != nil || indexed != "enabled" {
		t.Errorf("idx_routing_groups_enabled 索引的列 = %q（err=%v），期望 enabled", indexed, err)
	}

	_, err = s.db.ExecContext(ctx, `INSERT INTO routing_groups
        (alias, baseline_prompt_1m, baseline_completion_1m, models_json, filters_json, updated_at)
        VALUES ('raw', 1, 2, '[{"model_id":"a/b","tier":1}]', '{}', 7)`)
	if err != nil {
		t.Fatalf("只写必填列的 INSERT 失败: %v", err)
	}
	raw, err := s.GetGroupByAlias(ctx, "raw")
	if err != nil {
		t.Fatalf("GetGroupByAlias(raw): %v", err)
	}
	if raw.Protocol != router.ProtocolBoth || !raw.Enabled || raw.MaxDiscountRatio != 0.5 ||
		raw.PriceMode != openrouter.PriceModeBlended || raw.FailoverTTFTMs != 2500 || raw.CooldownSec != 90 ||
		len(raw.BlockedProviders) != 0 || !reflect.DeepEqual(raw.Schedule, router.Schedule{}) {
		t.Errorf("列默认值不符合契约: %+v", raw)
	}
}

func TestDefaultSettingsAreSeededOnce(t *testing.T) {
	s, _, path := openTemp(t)

	settings, err := s.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	want := router.GlobalConfig{FeeMultiplier: 1.055, PollIntervalSec: 60, AllowNullTelemetry: false, StickyTTLSec: 300}
	if settings != want {
		t.Errorf("默认设置 = %+v，期望 %+v", settings, want)
	}

	raw := map[string]string{}
	rows, err := s.db.QueryContext(ctx, "SELECT key, value FROM settings")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			t.Fatal(err)
		}
		raw[key] = value
	}
	rows.Close()
	wantRaw := map[string]string{
		"openrouter_api_key":   "",
		"fee_multiplier":       "1.055",
		"poll_interval_sec":    "60",
		"allow_null_telemetry": "false",
		"sticky_ttl_sec":       "300",
	}
	if !reflect.DeepEqual(raw, wantRaw) {
		t.Errorf("settings 表 = %v，期望 %v", raw, wantRaw)
	}

	if _, err := s.UpdateSettings(ctx, SettingsPatch{OpenRouterAPIKey: ptr("sk-or-v1-real"), FeeMultiplier: ptr(1.08)}); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	mustCreate(t, s, sampleGroup("smart"))
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("重新 Open: %v", err)
	}
	defer reopened.Close()
	settings, err = reopened.GetSettings(ctx)
	if err != nil {
		t.Fatalf("重新打开后 GetSettings: %v", err)
	}
	want.OpenRouterAPIKey, want.FeeMultiplier = "sk-or-v1-real", 1.08
	if settings != want {
		t.Errorf("重新打开后的设置 = %+v，期望保留改过的值 %+v", settings, want)
	}
	if n := rowCount(t, reopened, "SELECT key FROM settings"); n != 5 {
		t.Errorf("重新打开后 settings 有 %d 行，期望 5", n)
	}
	if groups, err := reopened.ListGroups(ctx); err != nil || len(groups) != 1 {
		t.Errorf("重新打开后路由组 = %v（err=%v），期望 1 个", groups, err)
	}
}

func TestUpdateSettingsPartialPatch(t *testing.T) {
	s, clock, _ := openTemp(t)

	clock.unix.Store(1_800_000_100)
	got, err := s.UpdateSettings(ctx, SettingsPatch{
		OpenRouterAPIKey:   ptr("sk-or-v1-first"),
		FeeMultiplier:      ptr(1.07),
		PollIntervalSec:    ptr(5),
		AllowNullTelemetry: ptr(true),
		StickyTTLSec:       ptr(0),
	})
	want := router.GlobalConfig{OpenRouterAPIKey: "sk-or-v1-first", FeeMultiplier: 1.07, PollIntervalSec: 5, AllowNullTelemetry: true, StickyTTLSec: 0}
	if err != nil || got != want {
		t.Fatalf("UpdateSettings = %+v（err=%v），期望 %+v", got, err, want)
	}

	clock.unix.Store(1_800_000_200)
	got, err = s.UpdateSettings(ctx, SettingsPatch{PollIntervalSec: ptr(120)})
	want.PollIntervalSec = 120
	if err != nil || got != want {
		t.Fatalf("只改 poll_interval_sec 后 = %+v（err=%v），期望 %+v", got, err, want)
	}
	if stored, err := s.GetSettings(ctx); err != nil || stored != want {
		t.Errorf("GetSettings = %+v（err=%v），期望 %+v", stored, err, want)
	}

	updatedAt := map[string]int64{}
	rows, err := s.db.QueryContext(ctx, "SELECT key, updated_at FROM settings")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var key string
		var at int64
		if err := rows.Scan(&key, &at); err != nil {
			t.Fatal(err)
		}
		updatedAt[key] = at
	}
	rows.Close()
	if updatedAt["poll_interval_sec"] != 1_800_000_200 || updatedAt["openrouter_api_key"] != 1_800_000_100 {
		t.Errorf("updated_at = %v，期望只有被改的键更新时间戳", updatedAt)
	}

	got, err = s.UpdateSettings(ctx, SettingsPatch{OpenRouterAPIKey: ptr("")})
	want.OpenRouterAPIKey = ""
	if err != nil || got != want {
		t.Errorf("显式清空密钥后 = %+v（err=%v），期望 %+v", got, err, want)
	}
}

func TestUpdateSettingsRejectsInvalidPatchAtomically(t *testing.T) {
	s, _, _ := openTemp(t)
	if _, err := s.UpdateSettings(ctx, SettingsPatch{OpenRouterAPIKey: ptr("sk-or-v1-real-key")}); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	before, err := s.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		patch SettingsPatch
		want  string
	}{
		{"回填脱敏掩码", SettingsPatch{OpenRouterAPIKey: ptr("sk-or-****-key"), FeeMultiplier: ptr(1.2)}, "****"},
		{"只有掩码", SettingsPatch{OpenRouterAPIKey: ptr("****")}, "****"},
		{"fee_multiplier 为 0", SettingsPatch{FeeMultiplier: ptr(0.0), PollIntervalSec: ptr(30)}, "fee_multiplier"},
		{"fee_multiplier 为负", SettingsPatch{FeeMultiplier: ptr(-1.0)}, "fee_multiplier"},
		{"fee_multiplier 低于下限", SettingsPatch{FeeMultiplier: ptr(0.001)}, "fee_multiplier"},
		{"fee_multiplier 高于上限", SettingsPatch{FeeMultiplier: ptr(100.5)}, "fee_multiplier"},
		{"fee_multiplier 为 +Inf", SettingsPatch{FeeMultiplier: ptr(math.Inf(1))}, "fee_multiplier"},
		{"poll_interval_sec 小于 5", SettingsPatch{StickyTTLSec: ptr(10), PollIntervalSec: ptr(4)}, "poll_interval_sec"},
		{"poll_interval_sec 超过上限", SettingsPatch{PollIntervalSec: ptr(86401)}, "poll_interval_sec"},
		{"sticky_ttl_sec 为负", SettingsPatch{AllowNullTelemetry: ptr(true), StickyTTLSec: ptr(-1)}, "sticky_ttl_sec"},
		{"sticky_ttl_sec 超过上限", SettingsPatch{StickyTTLSec: ptr(604801)}, "sticky_ttl_sec"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.UpdateSettings(ctx, tc.patch)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误 = %v，期望提到 %s", err, tc.want)
			}
			if !errors.Is(err, router.ErrInvalidConfig) {
				t.Errorf("错误 = %v，期望是 ErrInvalidConfig", err)
			}
			after, err := s.GetSettings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if after != before {
				t.Errorf("被拒绝的补丁改动了设置: %+v，期望保持 %+v", after, before)
			}
		})
	}
}

func TestGetSettingsReportsCorruptValue(t *testing.T) {
	s, _, _ := openTemp(t)
	if _, err := s.db.ExecContext(ctx, "UPDATE settings SET value = 'fast' WHERE key = 'poll_interval_sec'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSettings(ctx); err == nil || !strings.Contains(err.Error(), "poll_interval_sec") {
		t.Errorf("错误 = %v，期望指出 poll_interval_sec 无法解析", err)
	}
	if _, _, err := s.RouterConfig(ctx); err == nil {
		t.Error("设置损坏时 RouterConfig 应当返回错误")
	}
}

func TestRoutingGroupCRUD(t *testing.T) {
	s, clock, _ := openTemp(t)

	if groups, err := s.ListGroups(ctx); err != nil || groups == nil || len(groups) != 0 {
		t.Fatalf("空库的 ListGroups = %v（err=%v），期望空切片", groups, err)
	}

	created := mustCreate(t, s, sampleGroup("  smart  "))
	want := sampleGroup("smart")
	want.ID = created.ID
	if created.ID == 0 || created.UpdatedAt != 1_800_000_000 || !reflect.DeepEqual(created.GroupConfig, want) {
		t.Fatalf("CreateGroup = %+v，期望 %+v（alias 去掉首尾空白）", created, want)
	}

	byID, err := s.GetGroup(ctx, created.ID)
	if err != nil || !reflect.DeepEqual(byID, created) {
		t.Errorf("GetGroup = %+v（err=%v），期望 %+v", byID, err, created)
	}
	byAlias, err := s.GetGroupByAlias(ctx, "smart")
	if err != nil || !reflect.DeepEqual(byAlias, created) {
		t.Errorf("GetGroupByAlias = %+v（err=%v），期望 %+v", byAlias, err, created)
	}

	plain := sampleGroup("plain")
	plain.Enabled, plain.Protocol, plain.PriceMode = false, router.ProtocolMessages, openrouter.PriceModeStrict
	plain.Filters, plain.Schedule, plain.BlockedProviders = router.Filters{}, router.Schedule{}, nil
	second := mustCreate(t, s, plain)
	if second.ID <= created.ID {
		t.Errorf("第二个路由组的 ID = %d，期望大于 %d", second.ID, created.ID)
	}
	var filtersJSON, scheduleJSON, blockedJSON string
	err = s.db.QueryRowContext(ctx,
		"SELECT filters_json, schedule_json, blocked_providers_json FROM routing_groups WHERE id = ?", second.ID).
		Scan(&filtersJSON, &scheduleJSON, &blockedJSON)
	if err != nil || filtersJSON != "{}" || scheduleJSON != "{}" || blockedJSON != "[]" {
		t.Errorf("空的 JSON 列 = %q %q %q（err=%v），期望 {} {} []", filtersJSON, scheduleJSON, blockedJSON, err)
	}

	all, err := s.ListGroups(ctx)
	if err != nil || len(all) != 2 || all[0].Alias != "smart" || all[1].Alias != "plain" {
		t.Errorf("ListGroups = %+v（err=%v），期望按 id 升序的 smart、plain", all, err)
	}
	enabled, err := s.ListEnabledGroups(ctx)
	if err != nil || len(enabled) != 1 || enabled[0].Alias != "smart" {
		t.Errorf("ListEnabledGroups = %+v（err=%v），期望只有 smart", enabled, err)
	}

	clock.unix.Store(1_800_000_500)
	edited := created.GroupConfig
	edited.Alias, edited.Enabled, edited.MaxDiscountRatio = "smart-v2", false, 0.42
	edited.Models = []router.ModelCandidate{{ModelID: "z-ai/glm-5", Tier: 3}}
	edited.Schedule = router.Schedule{UTCStart: ptr(0), UTCEnd: ptr(600)}
	edited.BlockedProviders = []string{"Novita", "novita", " DeepInfra "}
	updated, err := s.UpdateGroup(ctx, edited)
	if err != nil {
		t.Fatalf("UpdateGroup: %v", err)
	}
	edited.BlockedProviders = []string{"novita", "deepinfra"}
	if updated.UpdatedAt != 1_800_000_500 || !reflect.DeepEqual(updated.GroupConfig, edited) {
		t.Errorf("UpdateGroup = %+v，期望 %+v（黑名单归一去重）", updated, edited)
	}
	stored, err := s.GetGroup(ctx, created.ID)
	if err != nil || !reflect.DeepEqual(stored, updated) {
		t.Errorf("更新后 GetGroup = %+v（err=%v），期望 %+v", stored, err, updated)
	}
	if stored.Schedule.UTCStart == nil || *stored.Schedule.UTCStart != 0 {
		t.Errorf("显式的 utc_start: 0 读回成 %v，期望保留指针", stored.Schedule.UTCStart)
	}
	if _, err := s.GetGroupByAlias(ctx, "smart"); !errors.Is(err, ErrNotFound) {
		t.Errorf("改名后旧 alias 的错误 = %v，期望 ErrNotFound", err)
	}
	if enabled, _ := s.ListEnabledGroups(ctx); len(enabled) != 0 {
		t.Errorf("两个组都停用后 ListEnabledGroups = %+v", enabled)
	}

	global, configs, err := s.RouterConfig(ctx)
	if err != nil || len(configs) != 2 || !reflect.DeepEqual(configs[0], updated.GroupConfig) || configs[1].Alias != "plain" {
		t.Errorf("RouterConfig 的路由组 = %+v（err=%v），期望含停用组在内的全部 2 个", configs, err)
	}
	if global.FeeMultiplier != 1.055 || global.PollIntervalSec != 60 {
		t.Errorf("RouterConfig 的设置 = %+v", global)
	}

	if err := s.DeleteGroup(ctx, created.ID); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	if err := s.DeleteGroup(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("重复删除的错误 = %v，期望 ErrNotFound", err)
	}
	if _, err := s.GetGroup(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("删除后 GetGroup 的错误 = %v，期望 ErrNotFound", err)
	}
	missing := edited
	missing.ID = 9999
	if _, err := s.UpdateGroup(ctx, missing); !errors.Is(err, ErrNotFound) {
		t.Errorf("更新不存在的路由组的错误 = %v，期望 ErrNotFound", err)
	}
	if remaining, _ := s.ListGroups(ctx); len(remaining) != 1 || remaining[0].Alias != "plain" {
		t.Errorf("删除后 ListGroups = %+v，期望只剩 plain", remaining)
	}
}

func TestAliasIsUnique(t *testing.T) {
	s, _, _ := openTemp(t)
	first := mustCreate(t, s, sampleGroup("smart"))
	second := mustCreate(t, s, sampleGroup("fast"))

	if _, err := s.CreateGroup(ctx, sampleGroup("smart")); !errors.Is(err, ErrAliasConflict) {
		t.Errorf("重复 alias 的 CreateGroup 错误 = %v，期望 ErrAliasConflict", err)
	}
	rename := second.GroupConfig
	rename.Alias = "smart"
	if _, err := s.UpdateGroup(ctx, rename); !errors.Is(err, ErrAliasConflict) {
		t.Errorf("改名成已有 alias 的 UpdateGroup 错误 = %v，期望 ErrAliasConflict", err)
	}
	same := first.GroupConfig
	same.CooldownSec = 10
	if _, err := s.UpdateGroup(ctx, same); err != nil {
		t.Errorf("不改 alias 的 UpdateGroup 失败: %v", err)
	}
	groups, err := s.ListGroups(ctx)
	if err != nil || len(groups) != 2 || groups[0].Alias != "smart" || groups[1].Alias != "fast" {
		t.Errorf("冲突之后的路由组 = %+v（err=%v），期望仍是 smart、fast", groups, err)
	}
}

func TestGroupValidationOnWrite(t *testing.T) {
	s, _, _ := openTemp(t)
	existing := mustCreate(t, s, sampleGroup("existing"))
	cases := []struct {
		name   string
		mutate func(*router.GroupConfig)
		want   string
	}{
		{"alias 为空", func(g *router.GroupConfig) { g.Alias = "   " }, "alias"},
		{"protocol 不认识", func(g *router.GroupConfig) { g.Protocol = "chat" }, "protocol"},
		{"price_mode 不认识", func(g *router.GroupConfig) { g.PriceMode = "cheapest" }, "price_mode"},
		{"baseline_prompt_1m 为 0", func(g *router.GroupConfig) { g.BaselinePrompt1M = 0 }, "baseline_prompt_1m"},
		{"baseline_completion_1m 为负", func(g *router.GroupConfig) { g.BaselineCompletion1M = -3 }, "baseline_completion_1m"},
		{"max_discount_ratio 为 0", func(g *router.GroupConfig) { g.MaxDiscountRatio = 0 }, "max_discount_ratio"},
		{"max_discount_ratio 为 1.5 倍原价", func(g *router.GroupConfig) { g.MaxDiscountRatio = 1.5 }, "max_discount_ratio"},
		{"failover_ttft_ms 为 0", func(g *router.GroupConfig) { g.FailoverTTFTMs = 0 }, "failover_ttft_ms"},
		{"failover_ttft_ms 超过上限", func(g *router.GroupConfig) { g.FailoverTTFTMs = 600_001 }, "failover_ttft_ms"},
		{"cooldown_sec 为负", func(g *router.GroupConfig) { g.CooldownSec = -1 }, "cooldown_sec"},
		{"cooldown_sec 超过上限", func(g *router.GroupConfig) { g.CooldownSec = 86401 }, "cooldown_sec"},
		{"grace_buffer_sec 为 3601", func(g *router.GroupConfig) { g.Schedule.GraceBufferSec = ptr(3601) }, "grace_buffer_sec"},
		{"min_uptime 为 +Inf", func(g *router.GroupConfig) { g.Filters.MinUptime = math.Inf(1) }, "min_uptime"},
		{"min_uptime 超过 100", func(g *router.GroupConfig) { g.Filters.MinUptime = 100.5 }, "min_uptime"},
		{"max_ttft_p90_ms 为 +Inf", func(g *router.GroupConfig) { g.Filters.MaxTTFTP90Ms = math.Inf(1) }, "max_ttft_p90_ms"},
		{"min_throughput_p90_tps 为 +Inf", func(g *router.GroupConfig) { g.Filters.MinThroughputP90TPS = math.Inf(1) }, "min_throughput_p90_tps"},
		{"min_throughput_p90_tps 为 NaN", func(g *router.GroupConfig) { g.Filters.MinThroughputP90TPS = math.NaN() }, "min_throughput_p90_tps"},
		{"候选模型为空", func(g *router.GroupConfig) { g.Models = nil }, "候选模型"},
		{"tier 小于 1", func(g *router.GroupConfig) { g.Models[0].Tier = 0 }, "tier"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			create := sampleGroup("candidate")
			tc.mutate(&create)
			if _, err := s.CreateGroup(ctx, create); err == nil || !strings.Contains(err.Error(), tc.want) || !errors.Is(err, router.ErrInvalidConfig) {
				t.Errorf("CreateGroup 的错误 = %v，期望提到 %s 的 ErrInvalidConfig", err, tc.want)
			}
			update := sampleGroup("existing")
			update.ID = existing.ID
			tc.mutate(&update)
			if _, err := s.UpdateGroup(ctx, update); err == nil || !strings.Contains(err.Error(), tc.want) || !errors.Is(err, router.ErrInvalidConfig) {
				t.Errorf("UpdateGroup 的错误 = %v，期望提到 %s 的 ErrInvalidConfig", err, tc.want)
			}
		})
	}
	groups, err := s.ListGroups(ctx)
	if err != nil || len(groups) != 1 || !reflect.DeepEqual(groups[0], existing) {
		t.Errorf("被拒绝的写入之后路由组 = %+v（err=%v），期望只有未改动的 existing", groups, err)
	}

	boundary := sampleGroup("boundary")
	boundary.MaxDiscountRatio, boundary.CooldownSec, boundary.Filters.MinUptime = 1.0, 0, 100
	boundary.Schedule.GraceBufferSec = ptr(3600)
	if _, err := s.CreateGroup(ctx, boundary); err != nil {
		t.Errorf("边界值 max_discount_ratio=1.0、cooldown_sec=0、min_uptime=100、grace_buffer_sec=3600 被拒绝: %v", err)
	}
}

func TestBlockProviderDeduplicates(t *testing.T) {
	s, clock, _ := openTemp(t)
	group := mustCreate(t, s, sampleGroup("smart"))
	other := mustCreate(t, s, sampleGroup("other"))

	clock.unix.Store(1_800_000_300)
	got, err := s.BlockProvider(ctx, group.ID, "  Novita/FP8 ")
	if err != nil {
		t.Fatalf("BlockProvider: %v", err)
	}
	if !slices.Equal(got.BlockedProviders, []string{"deepinfra", "novita/fp8"}) || got.UpdatedAt != 1_800_000_300 {
		t.Errorf("BlockProvider = %v（updated_at=%d），期望追加归一化后的 novita/fp8", got.BlockedProviders, got.UpdatedAt)
	}

	clock.unix.Store(1_800_000_400)
	for _, slug := range []string{"novita/fp8", "NOVITA/FP8", "DeepInfra", " deepinfra"} {
		got, err = s.BlockProvider(ctx, group.ID, slug)
		if err != nil {
			t.Fatalf("重复 BlockProvider(%q): %v", slug, err)
		}
		if !slices.Equal(got.BlockedProviders, []string{"deepinfra", "novita/fp8"}) {
			t.Errorf("重复拉黑 %q 后 = %v，期望不变", slug, got.BlockedProviders)
		}
	}
	stored, err := s.GetGroup(ctx, group.ID)
	if err != nil || !slices.Equal(stored.BlockedProviders, []string{"deepinfra", "novita/fp8"}) {
		t.Errorf("落库的黑名单 = %v（err=%v）", stored.BlockedProviders, err)
	}
	if stored.UpdatedAt != 1_800_000_300 {
		t.Errorf("重复拉黑改动了 updated_at: %d，期望保持 1800000300", stored.UpdatedAt)
	}
	want := group.GroupConfig
	want.BlockedProviders = []string{"deepinfra", "novita/fp8"}
	if !reflect.DeepEqual(stored.GroupConfig, want) {
		t.Errorf("BlockProvider 改动了别的字段: %+v，期望 %+v", stored.GroupConfig, want)
	}
	if untouched, _ := s.GetGroup(ctx, other.ID); !slices.Equal(untouched.BlockedProviders, []string{"deepinfra"}) {
		t.Errorf("另一个路由组的黑名单被改动: %v", untouched.BlockedProviders)
	}

	if _, err := s.BlockProvider(ctx, 9999, "novita"); !errors.Is(err, ErrNotFound) {
		t.Errorf("路由组不存在时的错误 = %v，期望 ErrNotFound", err)
	}
	if _, err := s.BlockProvider(ctx, group.ID, "   "); !errors.Is(err, router.ErrInvalidConfig) {
		t.Errorf("slug 为空时的错误 = %v，期望 ErrInvalidConfig", err)
	}
}

func TestOpenRejectsUnusablePaths(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{"", "   ", filepath.Join(dir, "a.db?mode=memory"), filepath.Join(dir, "a.db#frag")} {
		if s, err := Open(ctx, path); err == nil {
			s.Close()
			t.Errorf("Open(%q) 应当失败", path)
		}
	}
	missing := filepath.Join(dir, "no-such-dir", "arbiter.db")
	if s, err := Open(ctx, missing); err == nil {
		s.Close()
		t.Errorf("Open(%q) 应当失败：父目录不存在", missing)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Errorf("失败的 Open 在目录里留下了文件: %v（err=%v）", entries, err)
	}
}

func TestSixteenGoroutinesReadAndWriteWithoutBusy(t *testing.T) {
	s, _, _ := openTemp(t)
	shared := mustCreate(t, s, sampleGroup("shared"))

	const workers, rounds = 16, 12
	var wg sync.WaitGroup
	failures := make(chan error, workers*rounds*8)
	startLine := make(chan struct{})
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startLine
			report := func(op string, err error) bool {
				if err != nil {
					failures <- fmt.Errorf("worker %d %s: %w", w, op, err)
				}
				return err != nil
			}
			own, err := s.CreateGroup(ctx, sampleGroup(fmt.Sprintf("worker-%02d", w)))
			if report("CreateGroup", err) {
				return
			}
			for r := range rounds {
				_, err := s.UpdateSettings(ctx, SettingsPatch{
					PollIntervalSec: ptr(1000 + w*100 + r),
					StickyTTLSec:    ptr(w*100 + r),
				})
				report("UpdateSettings", err)

				edit := own.GroupConfig
				edit.CooldownSec, edit.FailoverTTFTMs = r, 1000+w
				edit.Models = append(slices.Clone(edit.Models), router.ModelCandidate{ModelID: fmt.Sprintf("worker/m-%d", r), Tier: r + 1})
				_, err = s.UpdateGroup(ctx, edit)
				report("UpdateGroup", err)

				_, err = s.BlockProvider(ctx, shared.ID, fmt.Sprintf("prov-%02d-%02d", w, r))
				report("BlockProvider", err)
				_, err = s.BlockProvider(ctx, shared.ID, "everyone-blocks-this")
				report("BlockProvider(common)", err)

				groups, err := s.ListGroups(ctx)
				if !report("ListGroups", err) && len(groups) < 2 {
					failures <- fmt.Errorf("worker %d ListGroups 只读到 %d 个路由组", w, len(groups))
				}
				_, err = s.GetSettings(ctx)
				report("GetSettings", err)
				_, _, err = s.RouterConfig(ctx)
				report("RouterConfig", err)
			}
		}()
	}
	close(startLine)
	wg.Wait()
	close(failures)

	busy, total := 0, 0
	for err := range failures {
		total++
		if strings.Contains(err.Error(), "SQLITE_BUSY") || strings.Contains(err.Error(), "database is locked") {
			busy++
		}
		if total <= 5 {
			t.Errorf("并发操作失败: %v", err)
		}
	}
	if busy != 0 || total != 0 {
		t.Fatalf("并发读写出现 %d 个错误，其中 SQLITE_BUSY %d 个，期望都是 0", total, busy)
	}

	groups, err := s.ListGroups(ctx)
	if err != nil {
		t.Fatalf("ListGroups: %v", err)
	}
	if len(groups) != workers+1 {
		t.Fatalf("最终有 %d 个路由组，期望 %d", len(groups), workers+1)
	}
	seen := map[string]bool{}
	for _, g := range groups {
		seen[g.Alias] = true
		if g.Alias == "shared" {
			if len(g.BlockedProviders) != workers*rounds+2 {
				t.Errorf("shared 的黑名单有 %d 项，期望 %d（原有 1 项 + 每个 worker 每轮 1 项 + 共用的 1 项）",
					len(g.BlockedProviders), workers*rounds+2)
			}
			unique := map[string]bool{}
			for _, slug := range g.BlockedProviders {
				unique[slug] = true
			}
			if len(unique) != len(g.BlockedProviders) {
				t.Errorf("shared 的黑名单里有重复项")
			}
			for w := range workers {
				for r := range rounds {
					if slug := fmt.Sprintf("prov-%02d-%02d", w, r); !unique[slug] {
						t.Errorf("shared 的黑名单缺少 %s：并发追加丢失了更新", slug)
					}
				}
			}
			continue
		}
		var w int
		if _, err := fmt.Sscanf(g.Alias, "worker-%02d", &w); err != nil {
			t.Errorf("意外的路由组 %q", g.Alias)
			continue
		}
		if g.CooldownSec != rounds-1 || g.FailoverTTFTMs != 1000+w || len(g.Models) != 3 ||
			g.Models[2] != (router.ModelCandidate{ModelID: fmt.Sprintf("worker/m-%d", rounds-1), Tier: rounds}) {
			t.Errorf("%s 的最终值 = cooldown %d、ttft %d、models %v，期望停在最后一轮的写入", g.Alias, g.CooldownSec, g.FailoverTTFTMs, g.Models)
		}
	}
	if len(seen) != workers+1 {
		t.Errorf("路由组的 alias 有重复: %v", seen)
	}

	settings, err := s.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	w, r := (settings.PollIntervalSec-1000)/100, (settings.PollIntervalSec-1000)%100
	if w < 0 || w >= workers || r != rounds-1 {
		t.Errorf("最终的 poll_interval_sec = %d，期望是某个 worker 最后一轮写入的值", settings.PollIntervalSec)
	}
	if settings.StickyTTLSec != w*100+r {
		t.Errorf("最终的 sticky_ttl_sec = %d 与 poll_interval_sec = %d 不是同一次写入：事务不是原子的",
			settings.StickyTTLSec, settings.PollIntervalSec)
	}
	if n := rowCount(t, s, "SELECT key FROM settings"); n != 5 {
		t.Errorf("settings 有 %d 行，期望 5", n)
	}
	if settings.FeeMultiplier != 1.055 || settings.OpenRouterAPIKey != "" {
		t.Errorf("没有被写过的设置项变了: %+v", settings)
	}
}
