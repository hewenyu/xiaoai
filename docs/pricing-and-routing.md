# 定价、存储与选路

本文描述 `internal/config`、`internal/store`、`internal/openrouter`、`internal/router` 的契约。理由见[存储与选路](../.agents/notes/implemented/architecture/2026-12-08-two-tier-cluster-anchor-routing-and-sqlite-dsn.md)、[锁价](../.agents/notes/implemented/architecture/2026-12-08-pricing-overrides-and-water-filling-max-price.md)。

依赖方向：`store` 导入 `router`，`router` 导入 `openrouter`。

## `internal/config`

`Load(getenv)` 读[环境变量](architecture.md#环境变量)，返回 `Config`。值为空或只含空白时，`LISTEN_ADDR`、`DB_PATH` 取默认值，`INTERNAL_API_KEY`、`ADMIN_PASSWORD` 返回带变量名的错误。

`ConstantTimeEqual(got, want)` 对两侧各取 SHA-256，用 `subtle.ConstantTimeCompare` 比较两个摘要。任一侧是空串时返回 `false`。

`BearerToken`、`BearerHeader` 见[路由与鉴权](proxy-and-admin.md#路由与鉴权)。

## `internal/store`

`Open(ctx, path)` 用 `modernc.org/sqlite` 打开数据库。DSN 的参数是常量 `dsnPragmas`（`internal/store/store.go`），连接数固定为 1。再确认 `PRAGMA journal_mode` 是 `wal`，否则返回错误；建表；写入缺失的默认设置项。`path` 为空或含 `?`、`#` 时返回错误。

表结构在常量 `schema`，没有外键：

- `settings(key, value, updated_at)`。五个键和默认值在 `defaultSettings`：`openrouter_api_key`、`fee_multiplier`、`poll_interval_sec`、`allow_null_telemetry`、`sticky_ttl_sec`。
- `routing_groups`，`alias` 唯一。四个 JSON 列的内容是 `router.GroupConfig` 对应字段的 JSON：`models_json`（`ModelCandidate` 数组）、`filters_json`（`Filters`）、`schedule_json`（`Schedule`）、`blocked_providers_json`（字符串数组）。

### 设置项

- `GetSettings` 返回 `router.GlobalConfig`。
- `UpdateSettings(SettingsPatch)` 只写补丁里非 `nil` 的字段，在一个事务里读、校验、写；含 `****` 的新密钥被拒绝。校验是 `router.GlobalConfig.Validate`：`0.01 <= fee_multiplier <= 100`、`5 <= poll_interval_sec <= 86400`、`0 <= sticky_ttl_sec <= 604800`。

### 路由组

`ListGroups`、`ListEnabledGroups`、`GetGroup`、`GetGroupByAlias`、`CreateGroup`、`UpdateGroup`、`DeleteGroup` 读写 `RoutingGroup`（`router.GroupConfig` 加 `UpdatedAt`）。写入前去掉 `alias` 首尾空白，黑名单转小写、去空白、去重，再执行 `router.GroupConfig.Validate`：

- `alias` 非空，不超过 128 字节。
- `protocol` 是 `messages`、`responses` 或 `both`；`price_mode` 是 `strict` 或 `blended`。
- `baseline_prompt_1m > 0`、`baseline_completion_1m > 0`、`0 < max_discount_ratio <= 1`、`1 <= failover_ttft_ms <= 600000`、`0 <= cooldown_sec <= 86400`。
- 候选模型非空，ID 是 `author/slug` 且不重复，`tier >= 1`。
- `filters` 的阈值是不为负的有限数，`min_uptime <= 100`；`schedule` 能编译（见"规则时间窗"）。

`BlockProvider(groupID, slug)` 在一个事务里读出黑名单、追加归一化后的 `slug`、写回；`slug` 已存在时不写。

`RouterConfig` 在一个事务里读出设置和全部路由组；`*Store` 是 `router.ConfigSource`。

记录不存在返回 `ErrNotFound`，`alias` 冲突返回 `ErrAliasConflict`，校验失败满足 `errors.Is(err, router.ErrInvalidConfig)`。

## `internal/openrouter`

### 客户端

`Client.ListEndpoints(ctx, apiKey, modelID)` 请求 `GET {BaseURL}/api/v1/models/{author}/{slug}/endpoints`，`BaseURL` 默认 `https://openrouter.ai`。`apiKey` 非空时才带 `Authorization: Bearer <apiKey>`。`modelID` 不是 `author/slug` 时不发请求。非 `200`、响应超过 8 MiB、JSON 解析失败都返回错误，错误信息不含密钥。

返回的 `Endpoint`：

- `Quantization` 转小写；`null` 和空串记为 `unknown`。
- `Pricing` 的价格字段是 `Price`（字符串），JSON 里的数字也接受。
- `LatencyP90Ms()` 返回毫秒：`perf_last_30m_by_workload.text_generation.latency.p90` 不小于 `latency_last_30m.p90` 的 500 倍时取前者，否则取 `latency_last_30m.p90`；`latency_last_30m` 为 `null` 时没有值。

### 价格求值

`CompilePricing(ep)` 返回 `PriceTable` 或剔除原因，`PriceTable.Evaluate(now, grace, promptTokens)` 返回裸单价 `BarePrice`（USD / 1M Tokens，不含手续费）。`EvaluatePricing` 合并两步。剔除原因是 `internal/openrouter/pricing.go` 的 `Reason*` 常量：

| 原因 | 条件 |
|---|---|
| `endpoint_status_down` | `status != 0` |
| `free_discount_trap` | `pricing.discount >= 1` |
| `nonzero_request_fee` | 生效的 `request` 不是 0，或无法解析 |
| `zero_or_negative_price` | 生效的输入或输出单价 `<= 0`，或无法解析成有限数 |
| `invalid_pricing` | `discount` 无法解析；override 的 `utc_days`、`utc_start`、`utc_end`、`min_prompt_tokens` 不合法 |

单价是单 Token 美元乘 10^6。`internal_reasoning > 0` 时输出单价取它和 `completion` 中较大的。价格不再乘 `(1 - discount)`。

`pricing.overrides` 按数组顺序求值，命中的后项只覆盖它自己带的字段。一项命中要同时满足：

- `min_prompt_tokens` 存在时，`promptTokens` 严格大于它。
- `utc_days` 非空时，`t.UTC().Weekday()` 在其中。接受全称和三字母缩写，不分大小写。
- `utc_start`、`utc_end`（`HHMM`）至少有一个时：缺省的 `utc_start` 取 `0`，`utc_end` 缺省或为 `0` 时取 `2400`。`start < end` 匹配 `start <= hhmm < end`；`start > end` 匹配 `hhmm >= start || hhmm < end`；相等时不匹配。

`Evaluate` 在 `GraceSamples(now, grace)` 的每个时刻求值：`now`、`now + grace`，以及两者之间的 UTC 分钟整点。输入、输出单价各取最大值；任一时刻被剔除，端点就被剔除。

`PriceTable.Boundaries(after, until)` 返回 `(after, until]` 内 override 窗口开关的时刻。`NextHike(now, grace, horizon)` 返回 `now + grace` 之后第一个单价上涨（或端点被剔除）的边界，`ClosingInSec` 是 `now` 到该边界前 `grace` 的秒数，向上取整。

### `max_price`

`ComputeMaxPrice(RedLine, BarePrice)` 返回 `PriceVerdict`。设 `d = max_discount_ratio`，`f = fee_multiplier`，`p0`、`c0` 是裸单价：

```
K_in  = baseline_prompt_1m × d ÷ f
K_out = baseline_completion_1m × d ÷ f
```

| `price_mode` | 入池条件 | `MaxPrice` |
|---|---|---|
| `strict` | `p0 <= K_in` 且 `c0 <= K_out` | `prompt = K_in`，`completion = K_out` |
| `blended` | `4·p0 + c0 <= B`、`p0 <= C_in`、`c0 <= C_out`，其中 `B = 4·K_in + K_out`，`C_in = 1.4·K_in`，`C_out = 1.4·K_out` | 见下 |

`blended` 的上限按三行计算：

```
S    = max(0, B − 4·p0 − c0)
M_c' = min(C_out, c0 + S/2);  M_p = min(C_in, (B − M_c') / 4)
M_c  = min(C_out, B − 4·M_p)
```

比较带 `1e-12` 的容差，下发的 `prompt`、`completion` 不低于 `p0`、`c0`，`request` 恒为 0。超红线，或输入、中间量、上限有一项不是有限正数时，`WithinRedLine` 为 `false`，`MaxPrice` 是零值。

`PriceVerdict` 还带含费成本 `RealPrompt1M = p0·f`、`RealCompletion1M = c0·f`，`WeightedRealCost1M = 4·RealPrompt1M + RealCompletion1M`，和它除以 `4·baseline_prompt_1m + baseline_completion_1m` 得到的 `WeightedDiscountRatio`。

## `internal/router`

`New(source, fetcher, opts...)` 接受 `ConfigSource`、`EndpointFetcher`（`*openrouter.Client` 满足它）和可选的 `WithClock`；`Clock` 提供 `Now` 和 `AfterFunc`，`SystemClock()` 返回系统时钟。

### 刷新与唤醒

- `Refresh(ctx)` 读配置，对启用且合法的路由组的候选模型去重后拉取 `/endpoints`（并发 4），编译 `Snapshot` 并经 `atomic.Pointer` 发布。配置加载失败时返回错误，快照不变。某个模型拉取失败时沿用它上一轮的端点，快照照常发布，返回各模型错误的合并。
- `Recompile(ctx)` 只拉取没成功拉取过的候选模型，其余用缓存的端点，不与 `Refresh` 并发执行。
- `Start(ctx)` 执行一次 `Refresh`，之后每 `poll_interval_sec` 秒一次，轮询的错误交给 `WithRefreshErrorHandler`；`ctx` 取消后不再轮询。`Close()` 停止轮询和边界定时器，等在途的 `Refresh`、`Recompile` 结束；之后两者返回错误，不读配置、不拉取。
- 每次发布快照时重设边界定时器。候选唤醒点是未来 7 天内每个边界 `T_b` 的 `T_b − G` 和 `T_b`，边界来自端点的 override 窗口和路由组的规则时间窗，`G` 是该组的 `grace_buffer_sec`。定时器取严格晚于 `now` 的最早一个；到点后用缓存的配置和端点重编译，不读配置源，不拉取。

### 规则时间窗

`Schedule` 的字段：`valid_from`、`valid_until`（Unix 秒，生效区间 `[valid_from, valid_until)`）、`grace_buffer_sec`（默认 15，范围 0 到 3600）、顶层 `utc_days`、`utc_start`、`utc_end`，以及子窗口数组 `windows`。顶层窗口和子窗口不接受跨 UTC 零点或 `start == end` 的时段。

时刻 `t` 生效的条件：在有效期内，命中顶层窗口，并且 `windows` 为空或命中其中一个。路由组在 `now` 可用，要求 `GraceSamples(now, G)` 的每个时刻都生效。

### 入池

配置不合法的路由组和 `GlobalConfig` 不合法时的全部路由组没有候选，`LivePools` 的 `ConfigError` 带原因。启用的路由组对每个候选模型的每个端点依次检查，第一条不满足的记为 `RejectedEndpoint.Reason`（常量在 `internal/router/snapshot.go`）：

1. `CompilePricing` 的剔除原因。
2. `missing_provider_tag`：`tag` 为空。
3. `blocked_provider`：黑名单不分大小写地命中完整 `tag`、`tag` 第一个 `/` 之前的部分或 `provider_name`。
4. `Evaluate(now, G, 0)` 的剔除原因。
5. `context_too_small`：`context_length < min_context_length`。
6. `quantization_not_allowed`：`allowed_quantizations` 非空且不含该端点的量化精度。
7. `null_telemetry`：`uptime_last_30m`、`latency_last_30m`、`throughput_last_30m` 有一项为 `null`，且 `allow_null_telemetry` 为 `false`。为 `true` 时入池，`HasCompleteTelemetry` 为 `false`。
8. `uptime_below_min`、`latency_above_max`、`throughput_below_min`：有值的测速项不满足 `min_uptime`、`max_ttft_p90_ms`、`min_throughput_p90_tps`。后两个阈值为 0 时不检查。延迟取 `LatencyP90Ms()`。
9. `above_red_line`：`ComputeMaxPrice` 判定超红线。
10. `duplicate_endpoint`：同一路由组里 `EndpointKey` 已经出现过。

`EndpointKey` 是 `model_id|tag|quantization`。

### 选路

`SelectCandidates(RouteRequest)` 返回 `Selection`：路由组的 `failover_ttft_ms`、`cooldown_sec`、`min_throughput_p90_tps` 和有序的 `Candidate`（带 `MaxPrice`、裸价、含费成本和测速值）。错误：

| 错误 | 条件 |
|---|---|
| `ErrNoSnapshot` | 没有发布过快照 |
| `ErrUnknownModel` | `Model` 不是任何路由组的 `alias` |
| `ErrGroupInvalid` | 路由组或全局设置不合法 |
| `ErrGroupDisabled` | 路由组停用 |
| `ErrProtocolMismatch` | `Protocol` 不是 `messages` 或 `responses`，或路由组不接受它 |
| `ErrOutsideSchedule` | 规则时间窗在 `[now, now + G]` 内不是一直生效 |
| `ErrNoCandidates` | 过滤后没有候选 |

候选依次经过：

1. 请求级过滤。去掉：冷却中的端点；`MaxOutputTokens` 超过 `max_completion_tokens` 的；`EstPromptTokens` 超过 `max_prompt_tokens` 的；两者之和超过 `context_length` 的；`HasTools` 而 `supported_parameters` 没有 `tools` 的；`HasStructuredOutput` 而没有 `structured_outputs` 或 `response_format` 的；带工具或结构化输出而量化精度不在 `tools_quantizations` 内的（未配置时不限）。`EstPromptTokens > 0` 且端点有 `min_prompt_tokens` 阶梯价时，用它重新 `Evaluate` 和 `ComputeMaxPrice`，超红线的去掉，其余按新价格排序。
2. 分层。`HasCompleteTelemetry` 为 `true` 的在前，其余在后，两层各自排序。
3. 锚点分簇。层内按 `WeightedRealCost1M` 升序，第一个端点是锚点，成本不超过 `锚点 × 1.05 + 1e-12` 的归入同一簇，第一个超出的开下一簇。
4. 簇内排序。依次比较：量化精度等级降序（`quantRank`，`internal/router/snapshot.go`）、`Tier` 降序、吞吐 p90 降序、`WeightedRealCost1M` 升序、`ModelID`、`ProviderTag`、`Quantization` 升序。
5. 粘性置顶。`(路由组, session_id)` 有未过期的 Sticky 记录，且记录的端点在上面的结果里时，把它移到第 0 位，其余顺序不变。

### 粘性、冷却、日志与看板

- `BindSession(alias, sessionID, key)` 写 Sticky 缓存，TTL 是 `sticky_ttl_sec`，为 0 时不写。`NormalizeSessionID` 把超过 256 字节、含控制字符或非法 UTF-8 的 `session_id` 换成 SHA-256 十六进制摘要；空串不参与粘性。缓存容量 `DefaultStickyCapacity`，写入时先清队首的过期记录，仍满则淘汰最早写入的。
- `MarkCooldown(key, d, reason)`、`IsCoolingDown(key)`、`ClearCooldown(key)`、`ListCooldowns(now)` 操作冷却池。重复标记只延长冷却，延长时 `CooldownEntry.Reason` 换成新值。
- `AppendLog(AuditEntry)` 写入容量 200 的环形缓冲区。字符串字段和冷却的 `reason` 截断到 256 字节（不切断 UTF-8 字符）并用 `strings.Clone` 复制。`ListLogs()` 返回副本，新的在前。
- `ActiveModels(now)` 返回启用、合法、规则时间窗生效且有未冷却候选的路由组，按 `alias` 升序。
- `OpenRouterAPIKey()` 返回快照的 `openrouter_api_key`，无快照时为空串。
- `LivePools(now)` 返回快照的编译时刻、下一个唤醒点、下次轮询时刻 `NextPollAt`（不轮询时为零值）、`PollIntervalSec` 和每个路由组的 `PoolView`（带 `GroupID`）：按无约束请求排出的升舱阶梯（`Rank` 从 1 起），冷却中的候选排在后面（`Rank` 为 0，带剩余秒数和 `CooldownReason`），每项带 `ClosingInSec`（无涨价边界时为 `nil`）；另有 `Rejected` 和 `FetchErrors`。
