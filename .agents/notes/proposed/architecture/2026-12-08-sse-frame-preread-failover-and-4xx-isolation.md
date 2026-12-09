# Agent Note: SSE 按完整帧预读后才提交响应，非 200 分四级处理，不把首字节当首包、不冷却客户端 4xx

Status: proposed

## Problem

端点慢或出错时网关要升舱（换下一个端点），下游不能察觉。障碍有四个：

- 响应头写出后不能再换端点。OpenRouter 在出字前先发 `: OPENROUTER PROCESSING` 注释、`ping` 和握手帧，把它们当首包，超时永远不触发。
- `/v1/responses` 的流可能没有 `event:` 行，事件类型只在 `data` 的 `type` 里。
- 坏请求的 `400` 若让端点进冷却池，一个客户端就能打空整个池。
- 下游读得慢时端点吞吐被低估。

## Proposal

全部在 `internal/proxy`。

**请求改写。** 请求体解析成 `map[string]json.RawMessage`，只改写顶层的 `model`、`provider`、`session_id`，删除 `models`、`route`、`fallbacks`，其余字段的原始字节不动。每次转发（含升舱）注入的 `provider` 必含 `only: [<endpoint_tag>]`、`allow_fallbacks: false`、`require_parameters: true`、`data_collection: "deny"`、`max_price: {"prompt": ..., "completion": ..., "request": 0}`；量化精度不是 `"unknown"` 时再带 `quantizations: [<quant>]`。转发前删掉请求头 `Accept-Encoding`、`x-api-key`、`Authorization` 和 Hop-by-Hop 头。

**帧解析。** 按空行切出完整 SSE 帧再判类型：有 `event:` 行用它，否则读 `data` 的 `type`。丢弃 `: OPENROUTER PROCESSING` 注释帧和 `ping` 帧。握手帧 `message_start`、`response.created`、`response.in_progress` 原样暂存，不算首包。零内容块的流直接到 `message_stop`，它算首包。

**提交。** 不设置 `http.Client.Timeout`。每次尝试有独立的 `attemptCtx`，`ttftTimer := time.AfterFunc(failover_ttft_ms, cancel)` 只给真首包计时。读到真首包后调用 `ttftTimer.Stop()`：返回 `false` 说明取消已启动，按超时处理；返回 `true` 后再查 `attemptCtx.Err()`。都通过才写响应头和 `200`，按原序回放握手帧，再边读边 `Flush()`。提交后由 180 秒空闲读看门狗接管。

**非 200 分四级。** 自上而下判定，命中即止：

- **账号级**（`401`、`402`）：中止，不冷却，返回本协议的错误体和 `502`；不透传 `401`，免得下游误判 `INTERNAL_API_KEY` 失效。
- **请求级**（`404`）：不冷却，同连接换下一个候选。
- **供应商级**（`408`、`429`、`5xx`、首包超时、提交前的流内错误帧或意外 EOF；`401`、`402`、`404` 之外 `error.metadata.provider_name` 非空的 `4xx`；其他非 `200` 状态码）：端点进冷却池，同连接换下一个候选。
- **客户端级**（其余没有 `error.metadata.provider_name` 的 `4xx`，如 `400`、`403`、`413`、`415`、`422`）：中止，不冷却，保留状态码，按本协议的错误结构透传。

候选耗尽时返回本协议的 `503`；没有低于红线的端点时不发上游请求，同样返回 `503`。

**吞吐 SLA。** 流结束后算吞吐，耗时扣除 `w.Write` 被下游反压占用的时间，低于路由组阈值的端点进冷却池。

## Alternatives considered

- **读到第一个字节就提交。** 落选：第一个字节是 `: OPENROUTER PROCESSING`，之后不能再换端点。
- **按行解析 SSE。** 落选：`event:` 和 `data:` 被拆开，没有 `event:` 行的流认不出类型。
- **用 `http.Client.Timeout` 限制首包。** 落选：它限制整个请求，长流中途被切断。
- **`ttftTimer.Stop()` 不看返回值、不复查 `attemptCtx`。** 落选：定时器已触发、取消还没跑完时首包到达，下游收到 `200` 后流立刻断开。
- **所有 4xx 都冷却并换端点。** 落选：坏请求在每个端点都失败，一次请求冷却整个池。
- **请求体反序列化成结构体再序列化。** 落选：没声明的字段丢失，违反同构透传。

## Acceptance criteria

用 `httptest.Server` 充当 OpenRouter，测 `internal/proxy` 的 `http.Handler`：

- 上游发 `: OPENROUTER PROCESSING` 和 `message_start` 后停住：超过 `failover_ttft_ms` 后换端点，下游只收到第二个端点的 `message_start`，第一个端点进冷却池；`response.created` 同理。
- 没有 `event:` 行的 `/v1/responses` 流被识别并提交；零内容块的 `message_stop` 流在首包超时前提交。
- 提交前的 `event: error`、`response.failed`、意外 EOF 触发冷却并换端点。
- 升舱前后上游收到的每个请求都带 `provider.only`、`allow_fallbacks: false`、`require_parameters: true`、`data_collection: "deny"` 和含 `"request": 0` 的 `max_price`；量化精度是 `"unknown"` 时没有 `quantizations`，否则有。
- 带 `error.metadata.provider_name` 的 `400`、`403` 触发冷却并升舱；不带时原状态码和错误体直透，冷却池为空。
- `401`、`402` 返回 `502`，不换端点、不冷却；`404` 换端点、不冷却；候选耗尽返回 `503`。
- 全部端点超红线时上游收到 0 个请求，两种协议各返回 `503`。
- 上游收到的请求没有 `Accept-Encoding` 和下游的 `x-api-key`；未知顶层字段逐字节保留；`models`、`route`、`fallbacks` 不存在。
- 下游读得慢时端点不因低吞吐进冷却池。
- 变异验证：把握手帧算作首包，或去掉 `provider_name` 判断，对应用例失败。

## Risks

- 握手帧清单写死在代码里，上游新增的握手事件会被当成首包。
- 有无 `provider_name` 的判断依赖 OpenRouter 的错误体格式。
