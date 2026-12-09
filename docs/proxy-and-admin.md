# 代理与管理 API

本文描述 `internal/proxy` 和 `internal/admin` 的契约。理由见 [SSE 预读与非 200 分级](../.agents/notes/implemented/architecture/2026-12-08-sse-frame-preread-failover-and-4xx-isolation.md)和[锁价](../.agents/notes/implemented/architecture/2026-12-08-pricing-overrides-and-water-filling-max-price.md)。

## `internal/proxy`

`New(router, internalAPIKey, opts...)` 的选项：`WithBaseURL`（默认 `openrouter.DefaultBaseURL`）、`WithClock`。`Register(mux)` 注册下面三条路由。请求路径只读 `*router.Router` 的内存状态。

### 路由与鉴权

| 路由 | 上游 | 凭据 |
|---|---|---|
| `POST /v1/messages` | `{BaseURL}/api/v1/messages` | 请求带 `x-api-key` 时取它，否则取 `Authorization: Bearer` |
| `POST /v1/responses` | `{BaseURL}/api/v1/responses` | `Authorization: Bearer` |
| `GET /v1/models` | 不访问上游 | 同 `/v1/messages` |

`Authorization` 头由 `config.BearerToken` 解析：`Bearer` 前缀不分大小写，令牌去掉首尾空白；`config.BearerHeader` 拼出发往上游的头。凭据经 `config.ConstantTimeEqual` 与 `INTERNAL_API_KEY` 比较。

`GET /v1/models` 返回 `{"object":"list","data":[...]}`。`data` 每项的 `id` 是 `router.ActiveModels` 的 `alias`，`object` 是 `model`，`created` 是快照编译时刻的 Unix 秒，`owned_by` 是 `or-arbiter`；没有可用模型或 `router.OpenRouterAPIKey()` 为空时 `data` 是 `[]`。

### 错误体

`/v1/messages` 的错误体是 `{"type":"error","error":{"type":T,"message":M}}`，`/v1/responses` 的是 `{"error":{"message":M,"type":T,"code":C}}`。`GET /v1/models` 在请求带 `x-api-key` 时用前一种，否则用后一种。取值在 `errorKind.shape()`（`internal/proxy/wire.go`）：

| 情形 | 状态码 | messages 的 `T` | responses 的 `T` / `C` |
|---|---|---|---|
| 凭据缺失或不匹配 | `401` | `authentication_error` | `invalid_request_error` / `invalid_api_key` |
| 请求体不合法 | `400` | `invalid_request_error` | `invalid_request_error` / `invalid_request` |
| 请求体超过 32 MiB | `413` | `request_too_large` | `invalid_request_error` / `request_too_large` |
| `model` 不是任何路由组的 `alias`，或路由组不接受该协议 | `404` | `not_found_error` | `invalid_request_error` / `model_not_found` |
| 没有可用端点 | `503` | `overloaded_error` | `budget_circuit_breaker` / `no_discounted_endpoint` |
| 候选全部失败 | `503` | `overloaded_error` | `budget_circuit_breaker` / `all_candidates_failed` |
| 上游返回 `401`、`402` | `502` | `api_error` | `upstream_error` / `upstream_account_error` |

### 请求解析

请求体解析成 `map[string]json.RawMessage`。顶层 `model` 必须是非空字符串，`stream` 必须是布尔值（缺省为 `false`），`max_tokens`（`/v1/messages`）或 `max_output_tokens`（`/v1/responses`）缺省、为 `null` 或是不为负的整数，否则返回 `400`。

传给 `router.SelectCandidates` 的 `RouteRequest`：

- `Model`：顶层 `model`；`MaxOutputTokens`：上面的 Token 上限字段。
- `HasTools`：顶层 `tools` 是非空数组。
- `HasStructuredOutput`：`output_config.format.type`（`/v1/messages`）或 `text.format.type`（`/v1/responses`）存在且不是 `text`。
- `EstPromptTokens`：`effectiveBodyLen(body) / 3`。连续的 Base64 字符（字母、数字、`+ / = - _`）超过 16384 字节时，这一段按 4800 字节计。
- `SessionID`：依次取请求头 `X-Session-ID`、`Session-Id`，顶层 `session_id`、`prompt_cache_key`、`metadata.user_id` 中第一个非空的。都没有时取 `system` 的原始字节、一个 `0x00`、`messages` 首项的原始字节拼接后的 SHA-256 十六进制；`/v1/responses` 用 `instructions` 和 `input` 首项（`input` 是字符串时取它本身）。两部分都为空时没有 `SessionID`。结果经 `router.NormalizeSessionID`。

### 不发上游请求的情形

`SelectCandidates` 返回 `ErrUnknownModel`、`ErrProtocolMismatch` 时返回 `404`；返回其他错误，或 `router.OpenRouterAPIKey()` 为空时返回 `503`。响应带 `X-Arbiter-Attempted: 0`，`X-Arbiter-Fail-Reason` 分别是 `unknown_model` 和 `empty_pool`。

### 上游请求

每次尝试（含升舱）重新构造请求：

- **请求体。** 删除顶层的 `models`、`route`、`fallbacks`；`model` 换成候选的模型 ID；`provider` 换成下面的对象；`SessionID` 非空时写入 `session_id`。其他顶层字段的值逐字节不变，字段按名字排序输出。
- **请求头。** 不转发 `Accept-Encoding`、`Authorization`、`X-Api-Key`、`Host`、`Content-Length`、`Cookie`、Hop-by-Hop 头和 `Connection` 点名的头；其余的头连同多个值原样转发。设置 `Content-Type: application/json` 和 `Authorization: Bearer <openrouter_api_key>`。查询串不转发。

```json
{
  "only": ["<ProviderTag>"],
  "allow_fallbacks": false,
  "quantizations": ["<Quantization>"],
  "require_parameters": true,
  "data_collection": "deny",
  "max_price": {"prompt": 0.0, "completion": 0.0, "request": 0}
}
```

`max_price.prompt`、`max_price.completion` 是候选的 `MaxPrice`。量化精度是 `unknown` 时没有 `quantizations`。

上游的 `http.Client` 不设 `Timeout`，不跟随重定向。

### 尝试与升舱

按 `Selection.Candidates` 的顺序尝试，序号（hop）从 0 起。每次尝试有独立的 context 和一个限时定时器，到点取消这次尝试。流式请求限时 `failover_ttft_ms`，非流式请求取它和 `nonStreamTimeout`（180 秒）中较大的。

非 `200` 的响应从上到下判定，命中即止：

| 条件 | 冷却 | 之后 |
|---|---|---|
| `401`、`402` | 否 | 结束，返回 `502`，`X-Arbiter-Fail-Reason: upstream_account_error` |
| `404` | 否 | 换下一个候选 |
| `408`、`429`、`5xx`、其他不是 `4xx` 的状态码 | 是 | 换下一个候选 |
| 其他 `4xx`，错误体的 `error.metadata.provider_name` 非空 | 是 | 换下一个候选 |
| 其他 `4xx` | 否 | 结束，状态码不变，`X-Arbiter-Fail-Reason: client_error`；错误体是合法 JSON 时原样返回，否则换成本协议的错误体 |

连接或读取错误、限时到点（`ttft_timeout`），以及下面两节里提交之前的失败，同样冷却并换下一个候选。这类失败发生时下游已经断开的，不冷却，请求结束。冷却时长是路由组的 `cooldown_sec`，冷却原因是 `internal/proxy/exchange.go` 的 `reason*` 常量。

候选用尽时返回 `503`，`X-Arbiter-Attempted` 是发出的上游请求数，`X-Arbiter-Fail-Reason` 是 `all_candidates_failed`。

### 流式响应

`stream` 为 `true` 时，上游 `200` 的响应体按空行（`\n\n` 或 `\r\n\r\n`）切成 SSE 帧。帧的类型取 `event:` 行，没有时取 `data` JSON 的顶层 `type`。只有注释行的帧和类型是 `ping` 的帧在整条流里被丢弃。

提交之前逐帧判定：

- **失败。** 类型是 `error` 或 `response.failed`；`data` 的顶层 `error` 或 `response.error` 非空，或 `response.status` 是 `failed`；`data` 是 `[DONE]`；没见过 `message_start` 就出现 `message_stop`；流结束；暂存的字节超过 2 MiB。
- **握手帧。** `/v1/messages` 的 `message_start`、`message_delta`；`/v1/responses` 的 `response.created`、`response.in_progress`、`response.queued`；没有类型的帧。握手帧原样暂存。
- **首包。** 其余的帧，包括 `message_start` 之后的 `message_stop` 和 `response.completed`。

读到首包后调用限时定时器的 `Stop()`。下游已断开、`Stop()` 返回 `false`，或这次尝试的 context 已取消时不提交，按限时到点处理。否则提交：调用 `router.BindSession`，写响应头和 `200`，一次写出暂存的帧，之后逐帧转发并 `Flush`。超过 4 MiB 的帧分段转发。

提交之后每次读上游都有 180 秒的空闲看门狗，到点取消这次尝试。提交之后的失败不换端点，不冷却。

### 非流式响应

`stream` 为 `false` 时，在限时内读完上游 `200` 的响应体（上限 32 MiB）并去掉首尾空白。它不是 JSON 对象，或顶层 `type` 是 `error`、`error` 非空、`status` 是 `failed` 时，按提交之前的失败处理。通过后按流式响应的规则提交，响应体是去掉首尾空白后的原始字节。

### 响应头

通过鉴权和解析的请求，响应都带 `X-Arbiter-Request-Id`（随机，同时是审计日志的 `RequestID`）和 `X-Arbiter-Group`（请求的 `model`；超过 256 字节或含控制字符时不设）。

提交的响应转发上游的 `Content-Type`（缺省时是 `text/event-stream` 或 `application/json`）和 `Cache-Control`，上游的其他响应头不转发。另有：

| 响应头 | 值 |
|---|---|
| `X-Arbiter-Model`、`X-Arbiter-Provider`、`X-Arbiter-Quantization` | 候选的模型 ID、`ProviderTag`、量化精度 |
| `X-Arbiter-Hop` | 候选的序号 |
| `X-Arbiter-Discount` | `WeightedDiscountRatio`，最多 4 位小数，去掉末尾的 0 后至少留 2 位（`0.28`、`0.275`） |
| `X-Arbiter-Price-In`、`X-Arbiter-Price-Out` | `RealPrompt1M`、`RealCompletion1M`，最多 6 位小数，至少 2 位 |

### 吞吐复盘

终止事件（`message_stop`；`response.completed`、`response.incomplete`）和 `usage` 只读以空行结束的帧，跳过 `data` 不是 JSON 也不是 `[DONE]` 的帧和超过 32 MiB 的帧。流在终止事件之后正常结束时计算：

```
净生成耗时 = 结束时刻 − 提交时刻 − 写下游与 Flush 的累计耗时
```

输出 Token 数取流里最后一个 `usage.output_tokens`（在 `message_delta` 的 `usage` 或 `response.usage` 里；`message_start` 的 `message.usage` 只取 `input_tokens`），没有时取转发的 `data` 负载字节数除以 4。路由组的 `min_throughput_p90_tps` 大于 0、输出不少于 64 Token、净生成耗时不少于 500 毫秒，且吞吐低于 `min_throughput_p90_tps` 的一半时，端点以 `low_throughput_sla` 进冷却池。

### 审计日志

每个通过鉴权和解析的请求结束时调用一次 `router.AppendLog`。`Outcome` 是 `internal/proxy/exchange.go` 的 `outcome*`、`fail*` 常量之一；`Hop`、`DiscountRatio` 来自最后尝试的候选，`PromptTokens`、`CompletionTokens` 来自上游的 `usage`。

## `internal/admin`

`New(store, router, adminPassword, opts...)` 的选项：`WithNow`。`Register(mux)` 把处理器挂在 `/admin/api/`。前端的调用见 [admin-console.md](admin-console.md)。

### CORS 与鉴权

- `Origin` 是 `http://localhost` 或 `http://127.0.0.1`（可带端口）时，响应带 `Access-Control-Allow-Origin`（原值）、`Access-Control-Allow-Headers: Authorization, Content-Type`、`Access-Control-Allow-Methods: GET, POST, PUT, DELETE, OPTIONS` 和 `Vary: Origin`。
- `OPTIONS` 请求不鉴权，返回 `204`。
- 其他请求的 `Authorization: Bearer`（同[路由与鉴权](#路由与鉴权)）经 `config.ConstantTimeEqual` 与 `ADMIN_PASSWORD` 比较，不匹配返回 `401`。
- 请求体上限 1 MiB。

错误体是 `{"error":{"code":C,"message":M}}`：

| `C` | 状态码 | 条件 |
|---|---|---|
| `unauthorized` | `401` | 密码缺失或不匹配 |
| `invalid_request` | `400` | 请求体不是 JSON；`id` 或冷却键缺失、不合法 |
| `invalid_config` | `400` | `errors.Is(err, router.ErrInvalidConfig)` |
| `not_found` | `404` | `store.ErrNotFound` |
| `alias_conflict` | `409` | `store.ErrAliasConflict` |
| `internal_error` | `500` | 其他存储错误 |

### 接口

| 方法与路径 | 行为 |
|---|---|
| `GET /admin/api/settings` | 返回 `fee_multiplier`、`poll_interval_sec`、`allow_null_telemetry`、`sticky_ttl_sec`、`has_openrouter_api_key`、`openrouter_api_key_masked` |
| `PUT /admin/api/settings` | 只改请求体里出现的字段，返回同上。`openrouter_api_key` 缺省、为 `null` 或去掉首尾空白后为空时保留原值，含 `****` 时返回 `400`。保存后密钥非空则调用 `router.Refresh`，否则调用 `router.Recompile` |
| `GET /admin/api/groups` | `{"groups":[...]}` |
| `POST /admin/api/groups` | 创建路由组，返回 `201` 和它 |
| `PUT /admin/api/groups/{id}`、`PUT /admin/api/groups` | 整体替换路由组。`id` 取路径、查询参数 `id` 或请求体的 `id`；两处不一致返回 `400` |
| `DELETE /admin/api/groups/{id}`、`DELETE /admin/api/groups?id=` | 删除，返回 `{"deleted":true}` |
| `POST /admin/api/groups/{id}/block-provider` | 请求体 `{"provider":"<slug>"}`，调用 `store.BlockProvider`，返回路由组 |
| `POST /admin/api/refresh` | 调用 `router.Refresh`，返回 `compiled_at`、`next_wake_at`、`next_poll_at`、`poll_interval_sec` 和 `groups`、`candidates`、`rejected`、`fetch_errors` 四个计数 |
| `GET /admin/api/pools/live` | 返回 `compiled_at`、`next_wake_at`、`next_poll_at`、`poll_interval_sec`、`now`、`pools`（`router.LivePools`）和 `cooldowns`（`router.ListCooldowns`） |
| `DELETE /admin/api/cooldowns?key=`、`DELETE /admin/api/cooldowns/{id}` | `key` 是冷却键，`{id}` 是冷却键的 Base64 RawURL 编码（`cooldowns` 每项的 `id`）。调用 `router.ClearCooldown`，返回 `{"cleared":<bool>}` |
| `GET /admin/api/logs` | `{"logs":[...]}`，内容是 `router.ListLogs` |

- `openrouter_api_key_masked`：没有密钥时是空串，密钥不足 20 字节时是 `****`，否则是前 6 字节、`****`、后 4 字节。完整密钥不出现在任何响应里。
- 路由组、路由池、冷却项和日志的 JSON 字段是 `internal/admin/handlers.go` 里各个 `*View` 类型的标签。没有元素的数组序列化成 `[]`。快照、冷却和日志的时刻是 UTC RFC 3339 字符串；路由组的 `updated_at` 和 `schedule` 的 `valid_from`、`valid_until` 是 Unix 秒。`filters`、`schedule` 恒为对象，子字段按 `router.Filters`、`router.Schedule` 的 `omitempty` 省略。
- `next_poll_at` 是轮询定时器下次触发的时刻（`LiveView.NextPollAt`），不轮询时为 `null`；`Recompile` 不改变它。
- `POST`、`PUT` 路由组时，请求体里缺省的字段取 `decodeGroup` 里的默认值，不取已存记录的值。
- 创建、更新、删除路由组和拉黑供应商成功后调用 `router.Recompile`。
- `Refresh`、`Recompile` 返回的错误不改变状态码，写在响应的 `refresh_error`。
