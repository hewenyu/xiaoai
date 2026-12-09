package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/hewenyu/xiaoai/internal/openrouter"
	"github.com/hewenyu/xiaoai/internal/router"
)

const (
	driverName = "sqlite"
	dsnPragmas = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(0)"

	keyOpenRouterAPIKey   = "openrouter_api_key"
	keyFeeMultiplier      = "fee_multiplier"
	keyPollIntervalSec    = "poll_interval_sec"
	keyAllowNullTelemetry = "allow_null_telemetry"
	keyStickyTTLSec       = "sticky_ttl_sec"

	maskedKeyMarker = "****"

	schema = `
CREATE TABLE IF NOT EXISTS settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS routing_groups (
    id                      INTEGER PRIMARY KEY AUTOINCREMENT,
    alias                   TEXT NOT NULL UNIQUE,
    protocol                TEXT NOT NULL DEFAULT 'both',
    enabled                 INTEGER NOT NULL DEFAULT 1,
    baseline_prompt_1m      REAL NOT NULL,
    baseline_completion_1m  REAL NOT NULL,
    max_discount_ratio      REAL NOT NULL DEFAULT 0.50,
    price_mode              TEXT NOT NULL DEFAULT 'blended',
    failover_ttft_ms        INTEGER NOT NULL DEFAULT 2500,
    cooldown_sec            INTEGER NOT NULL DEFAULT 90,
    models_json             TEXT NOT NULL,
    filters_json            TEXT NOT NULL,
    schedule_json           TEXT NOT NULL DEFAULT '{}',
    blocked_providers_json  TEXT NOT NULL DEFAULT '[]',
    updated_at              INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_routing_groups_enabled ON routing_groups(enabled);
`

	groupColumns = `id, alias, protocol, enabled, baseline_prompt_1m, baseline_completion_1m,
        max_discount_ratio, price_mode, failover_ttft_ms, cooldown_sec,
        models_json, filters_json, schedule_json, blocked_providers_json, updated_at`
)

var (
	ErrNotFound      = errors.New("记录不存在")
	ErrAliasConflict = errors.New("alias 已被另一个路由组占用")
)

var defaultSettings = [...]struct{ key, value string }{
	{keyOpenRouterAPIKey, ""},
	{keyFeeMultiplier, "1.055"},
	{keyPollIntervalSec, "60"},
	{keyAllowNullTelemetry, "false"},
	{keyStickyTTLSec, "300"},
}

type SettingsPatch struct {
	OpenRouterAPIKey   *string
	FeeMultiplier      *float64
	PollIntervalSec    *int
	AllowNullTelemetry *bool
	StickyTTLSec       *int
}

type RoutingGroup struct {
	router.GroupConfig
	UpdatedAt int64
}

type Store struct {
	db  *sql.DB
	now func() time.Time
}

var _ router.ConfigSource = (*Store)(nil)

type Option func(*Store)

func WithNow(now func() time.Time) Option {
	return func(s *Store) { s.now = now }
}

func Open(ctx context.Context, path string, opts ...Option) (*Store, error) {
	if strings.TrimSpace(path) == "" || strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("数据库路径 %q 不合法：不能为空，不能含 ? 或 #", path)
	}
	db, err := sql.Open(driverName, path+"?"+dsnPragmas)
	if err != nil {
		return nil, fmt.Errorf("打开数据库 %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(0)

	s := &Store{db: db, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	if err := s.init(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("初始化数据库 %s: %w", path, err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) init(ctx context.Context) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var journalMode string
		if err := tx.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journalMode); err != nil {
			return fmt.Errorf("读取 journal_mode: %w", err)
		}
		if !strings.EqualFold(journalMode, "wal") {
			return fmt.Errorf("journal_mode 是 %q，要求 wal", journalMode)
		}
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return fmt.Errorf("建表: %w", err)
		}
		updatedAt := s.now().Unix()
		for _, d := range defaultSettings {
			if _, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO settings (key, value, updated_at) VALUES (?, ?, ?)`,
				d.key, d.value, updatedAt); err != nil {
				return fmt.Errorf("写入默认设置 %s: %w", d.key, err)
			}
		}
		return nil
	})
}

func (s *Store) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) GetSettings(ctx context.Context) (router.GlobalConfig, error) {
	return readSettings(ctx, s.db)
}

func readSettings(ctx context.Context, q queryer) (router.GlobalConfig, error) {
	rows, err := q.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return router.GlobalConfig{}, fmt.Errorf("读取设置: %w", err)
	}
	defer rows.Close()
	values := make(map[string]string, len(defaultSettings))
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return router.GlobalConfig{}, fmt.Errorf("读取设置: %w", err)
		}
		values[key] = value
	}
	if err := rows.Err(); err != nil {
		return router.GlobalConfig{}, fmt.Errorf("读取设置: %w", err)
	}
	for _, d := range defaultSettings {
		if _, ok := values[d.key]; !ok {
			return router.GlobalConfig{}, fmt.Errorf("设置项 %s 缺失", d.key)
		}
	}
	cfg := router.GlobalConfig{OpenRouterAPIKey: values[keyOpenRouterAPIKey]}
	if cfg.FeeMultiplier, err = strconv.ParseFloat(values[keyFeeMultiplier], 64); err != nil {
		return router.GlobalConfig{}, corruptSetting(keyFeeMultiplier, err)
	}
	if cfg.PollIntervalSec, err = strconv.Atoi(values[keyPollIntervalSec]); err != nil {
		return router.GlobalConfig{}, corruptSetting(keyPollIntervalSec, err)
	}
	if cfg.AllowNullTelemetry, err = strconv.ParseBool(values[keyAllowNullTelemetry]); err != nil {
		return router.GlobalConfig{}, corruptSetting(keyAllowNullTelemetry, err)
	}
	if cfg.StickyTTLSec, err = strconv.Atoi(values[keyStickyTTLSec]); err != nil {
		return router.GlobalConfig{}, corruptSetting(keyStickyTTLSec, err)
	}
	return cfg, nil
}

func corruptSetting(key string, err error) error {
	return fmt.Errorf("设置项 %s 的值无法解析: %w", key, err)
}

func (s *Store) UpdateSettings(ctx context.Context, patch SettingsPatch) (router.GlobalConfig, error) {
	if patch.OpenRouterAPIKey != nil && strings.Contains(*patch.OpenRouterAPIKey, maskedKeyMarker) {
		return router.GlobalConfig{}, fmt.Errorf("%w: openrouter_api_key 含脱敏掩码 %s，拒绝写入", router.ErrInvalidConfig, maskedKeyMarker)
	}
	var updated router.GlobalConfig
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		current, err := readSettings(ctx, tx)
		if err != nil {
			return err
		}
		updated = current
		changes := make(map[string]string)
		if patch.OpenRouterAPIKey != nil {
			updated.OpenRouterAPIKey = *patch.OpenRouterAPIKey
			changes[keyOpenRouterAPIKey] = updated.OpenRouterAPIKey
		}
		if patch.FeeMultiplier != nil {
			updated.FeeMultiplier = *patch.FeeMultiplier
			changes[keyFeeMultiplier] = strconv.FormatFloat(updated.FeeMultiplier, 'g', -1, 64)
		}
		if patch.PollIntervalSec != nil {
			updated.PollIntervalSec = *patch.PollIntervalSec
			changes[keyPollIntervalSec] = strconv.Itoa(updated.PollIntervalSec)
		}
		if patch.AllowNullTelemetry != nil {
			updated.AllowNullTelemetry = *patch.AllowNullTelemetry
			changes[keyAllowNullTelemetry] = strconv.FormatBool(updated.AllowNullTelemetry)
		}
		if patch.StickyTTLSec != nil {
			updated.StickyTTLSec = *patch.StickyTTLSec
			changes[keyStickyTTLSec] = strconv.Itoa(updated.StickyTTLSec)
		}
		if err := updated.Validate(); err != nil {
			return err
		}
		updatedAt := s.now().Unix()
		for key, value := range changes {
			if _, err := tx.ExecContext(ctx,
				`UPDATE settings SET value = ?, updated_at = ? WHERE key = ?`, value, updatedAt, key); err != nil {
				return fmt.Errorf("写入设置项 %s: %w", key, err)
			}
		}
		return nil
	})
	if err != nil {
		return router.GlobalConfig{}, err
	}
	return updated, nil
}

func (s *Store) ListGroups(ctx context.Context) ([]RoutingGroup, error) {
	return queryGroups(ctx, s.db, `SELECT `+groupColumns+` FROM routing_groups ORDER BY id`)
}

func (s *Store) ListEnabledGroups(ctx context.Context) ([]RoutingGroup, error) {
	return queryGroups(ctx, s.db, `SELECT `+groupColumns+` FROM routing_groups WHERE enabled = 1 ORDER BY id`)
}

func (s *Store) GetGroup(ctx context.Context, id int64) (RoutingGroup, error) {
	return oneGroup(queryGroups(ctx, s.db, `SELECT `+groupColumns+` FROM routing_groups WHERE id = ?`, id))
}

func (s *Store) GetGroupByAlias(ctx context.Context, alias string) (RoutingGroup, error) {
	return oneGroup(queryGroups(ctx, s.db, `SELECT `+groupColumns+` FROM routing_groups WHERE alias = ?`, alias))
}

func oneGroup(groups []RoutingGroup, err error) (RoutingGroup, error) {
	if err != nil {
		return RoutingGroup{}, err
	}
	if len(groups) == 0 {
		return RoutingGroup{}, ErrNotFound
	}
	return groups[0], nil
}

func queryGroups(ctx context.Context, q queryer, query string, args ...any) ([]RoutingGroup, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("读取路由组: %w", err)
	}
	defer rows.Close()
	groups := []RoutingGroup{}
	for rows.Next() {
		var (
			g                                       RoutingGroup
			protocol, priceMode                     string
			models, filters, schedule, blockedSlugs string
		)
		if err := rows.Scan(&g.ID, &g.Alias, &protocol, &g.Enabled, &g.BaselinePrompt1M, &g.BaselineCompletion1M,
			&g.MaxDiscountRatio, &priceMode, &g.FailoverTTFTMs, &g.CooldownSec,
			&models, &filters, &schedule, &blockedSlugs, &g.UpdatedAt); err != nil {
			return nil, fmt.Errorf("读取路由组: %w", err)
		}
		g.Protocol, g.PriceMode = router.Protocol(protocol), openrouter.PriceMode(priceMode)
		for _, column := range []struct {
			name string
			raw  string
			dst  any
		}{
			{"models_json", models, &g.Models},
			{"filters_json", filters, &g.Filters},
			{"schedule_json", schedule, &g.Schedule},
			{"blocked_providers_json", blockedSlugs, &g.BlockedProviders},
		} {
			if err := json.Unmarshal([]byte(column.raw), column.dst); err != nil {
				return nil, fmt.Errorf("路由组 %s 的 %s 无法解析: %w", g.Alias, column.name, err)
			}
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("读取路由组: %w", err)
	}
	return groups, nil
}

type groupRow struct {
	models, filters, schedule, blocked string
}

func encodeGroup(cfg *router.GroupConfig) (groupRow, error) {
	cfg.Alias = strings.TrimSpace(cfg.Alias)
	cfg.BlockedProviders = normalizeSlugs(cfg.BlockedProviders)
	if err := cfg.Validate(); err != nil {
		return groupRow{}, err
	}
	var row groupRow
	for _, column := range []struct {
		name string
		src  any
		dst  *string
	}{
		{"models_json", cfg.Models, &row.models},
		{"filters_json", cfg.Filters, &row.filters},
		{"schedule_json", cfg.Schedule, &row.schedule},
		{"blocked_providers_json", cfg.BlockedProviders, &row.blocked},
	} {
		encoded, err := json.Marshal(column.src)
		if err != nil {
			return groupRow{}, fmt.Errorf("编码 %s: %w", column.name, err)
		}
		*column.dst = string(encoded)
	}
	return row, nil
}

func normalizeSlug(slug string) string { return strings.ToLower(strings.TrimSpace(slug)) }

func normalizeSlugs(slugs []string) []string {
	out := make([]string, 0, len(slugs))
	seen := make(map[string]struct{}, len(slugs))
	for _, slug := range slugs {
		slug = normalizeSlug(slug)
		if _, dup := seen[slug]; dup || slug == "" {
			continue
		}
		seen[slug] = struct{}{}
		out = append(out, slug)
	}
	return out
}

func (s *Store) CreateGroup(ctx context.Context, cfg router.GroupConfig) (RoutingGroup, error) {
	row, err := encodeGroup(&cfg)
	if err != nil {
		return RoutingGroup{}, err
	}
	updatedAt := s.now().Unix()
	res, err := s.db.ExecContext(ctx, `INSERT INTO routing_groups
        (alias, protocol, enabled, baseline_prompt_1m, baseline_completion_1m,
         max_discount_ratio, price_mode, failover_ttft_ms, cooldown_sec,
         models_json, filters_json, schedule_json, blocked_providers_json, updated_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		cfg.Alias, string(cfg.Protocol), cfg.Enabled, cfg.BaselinePrompt1M, cfg.BaselineCompletion1M,
		cfg.MaxDiscountRatio, string(cfg.PriceMode), cfg.FailoverTTFTMs, cfg.CooldownSec,
		row.models, row.filters, row.schedule, row.blocked, updatedAt)
	if err != nil {
		return RoutingGroup{}, writeGroupError("创建", cfg.Alias, err)
	}
	if cfg.ID, err = res.LastInsertId(); err != nil {
		return RoutingGroup{}, fmt.Errorf("创建路由组 %s: %w", cfg.Alias, err)
	}
	return RoutingGroup{GroupConfig: cfg, UpdatedAt: updatedAt}, nil
}

func (s *Store) UpdateGroup(ctx context.Context, cfg router.GroupConfig) (RoutingGroup, error) {
	row, err := encodeGroup(&cfg)
	if err != nil {
		return RoutingGroup{}, err
	}
	updatedAt := s.now().Unix()
	res, err := s.db.ExecContext(ctx, `UPDATE routing_groups SET
        alias = ?, protocol = ?, enabled = ?, baseline_prompt_1m = ?, baseline_completion_1m = ?,
        max_discount_ratio = ?, price_mode = ?, failover_ttft_ms = ?, cooldown_sec = ?,
        models_json = ?, filters_json = ?, schedule_json = ?, blocked_providers_json = ?, updated_at = ?
        WHERE id = ?`,
		cfg.Alias, string(cfg.Protocol), cfg.Enabled, cfg.BaselinePrompt1M, cfg.BaselineCompletion1M,
		cfg.MaxDiscountRatio, string(cfg.PriceMode), cfg.FailoverTTFTMs, cfg.CooldownSec,
		row.models, row.filters, row.schedule, row.blocked, updatedAt, cfg.ID)
	if err != nil {
		return RoutingGroup{}, writeGroupError("更新", cfg.Alias, err)
	}
	if err := requireOneRow(res); err != nil {
		return RoutingGroup{}, err
	}
	return RoutingGroup{GroupConfig: cfg, UpdatedAt: updatedAt}, nil
}

func (s *Store) DeleteGroup(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM routing_groups WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("删除路由组 %d: %w", id, err)
	}
	return requireOneRow(res)
}

func (s *Store) BlockProvider(ctx context.Context, groupID int64, slug string) (RoutingGroup, error) {
	slug = normalizeSlug(slug)
	if slug == "" {
		return RoutingGroup{}, fmt.Errorf("%w: 供应商 slug 不能为空", router.ErrInvalidConfig)
	}
	var group RoutingGroup
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		group, err = oneGroup(queryGroups(ctx, tx, `SELECT `+groupColumns+` FROM routing_groups WHERE id = ?`, groupID))
		if err != nil {
			return err
		}
		merged := normalizeSlugs(append(group.BlockedProviders, slug))
		if len(merged) == len(group.BlockedProviders) {
			return nil
		}
		encoded, err := json.Marshal(merged)
		if err != nil {
			return fmt.Errorf("编码 blocked_providers_json: %w", err)
		}
		group.BlockedProviders, group.UpdatedAt = merged, s.now().Unix()
		_, err = tx.ExecContext(ctx,
			`UPDATE routing_groups SET blocked_providers_json = ?, updated_at = ? WHERE id = ?`,
			string(encoded), group.UpdatedAt, groupID)
		if err != nil {
			return fmt.Errorf("拉黑供应商 %s: %w", slug, err)
		}
		return nil
	})
	if err != nil {
		return RoutingGroup{}, err
	}
	return group, nil
}

func (s *Store) RouterConfig(ctx context.Context) (router.GlobalConfig, []router.GroupConfig, error) {
	var (
		global router.GlobalConfig
		groups []RoutingGroup
	)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var err error
		if global, err = readSettings(ctx, tx); err != nil {
			return err
		}
		groups, err = queryGroups(ctx, tx, `SELECT `+groupColumns+` FROM routing_groups ORDER BY id`)
		return err
	})
	if err != nil {
		return router.GlobalConfig{}, nil, err
	}
	configs := make([]router.GroupConfig, len(groups))
	for i, g := range groups {
		configs[i] = g.GroupConfig
	}
	return global, configs, nil
}

func requireOneRow(res sql.Result) error {
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func writeGroupError(action, alias string, err error) error {
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		return fmt.Errorf("%w: %s", ErrAliasConflict, alias)
	}
	return fmt.Errorf("%s路由组 %s: %w", action, alias, err)
}
