# Agent Note: SSE 按完整帧预读后才提交响应，非 200 分四级处理，不把首字节当首包、不冷却客户端 4xx

Status: implemented

## Problem

端点慢或出错时网关要升舱（换下一个端点），下游不能察觉。障碍有四个：

- 响应头写出后不能再换端点。OpenRouter 在出字前先发 `: OPENROUTER PROCESSING` 注释、`ping` 和握手帧，把它们当首包，超时永远不触发。
- `/v1/responses` 的流可能没有 `event:` 行，事件类型只在 `data` 的 `type` 里。
- 坏请求的 `400` 若让端点进冷却池，一个客户端就能打空整个池。
- 下游读得慢时端点吞吐被低估。

## Decision

全部在 `internal/proxy`，行为契约在 [docs/proxy-and-admin.md](../../../../docs/proxy-and-admin.md)。

**请求改写。** 请求体解析成 `map[string]json.RawMessage`，只改写顶层的 `model`、`provider`、`session_id`，删除 `models`、`route`、`fallbacks`，其余字段的原始字节不动。对象由 `encodeObject` 拼出，不经 `json.Marshal`：它会压缩 `RawMessage` 的空白并转义 `<`、`>`、`&`。每次转发（含升舱）注入的 `provider` 必含 `only`、`allow_fallbacks: false`、`require_parameters: true`、`data_collection: "deny"` 和带 `"request": 0` 的 `max_price`；量化精度不是 `"unknown"` 时再带 `quantizations`。转发前删掉请求头 `Accept-Encoding`、`x-api-key`、`Authorization`、`Cookie` 和 Hop-by-Hop 头。

**帧解析。** 按空行切出完整 SSE 帧再判类型：有 `event:` 行用它，否则读 `data` 的 `type`。注释帧和 `ping` 帧在整条流里丢弃。握手帧 `message_start`、`message_delta`、`response.created`、`response.in_progress`、`response.queued` 原样暂存，不算首包，暂存上限 2 MiB。清单之外的帧都算首包，零内容块的流里 `message_stop` 也算。

**提交。** 不设置 `http.Client.Timeout`。每次尝试有独立的 `attemptCtx`，首包定时器到点取消它。读到首包后调用定时器的 `Stop()`：返回 `false` 说明取消已启动，按超时处理；返回 `true` 后再查 `attemptCtx.Err()`。都通过才写响应头和 `200`，回放握手帧，再边读边 `Flush()`，由 180 秒空闲读看门狗接管。非流式响应限时取 `failover_ttft_ms` 和 180 秒中较大的，读完、校验后提交。

**非 200 分四级。** 自上而下判定，命中即止：

- **账号级**（`401`、`402`）：中止，不冷却，返回本协议的错误体和 `502`；不透传 `401`，免得下游误判 `INTERNAL_API_KEY` 失效。
- **请求级**（`404`）：不冷却，同连接换下一个候选。
- **供应商级**（`408`、`429`、`5xx`、首包超时、提交前的流内错误帧或意外 EOF；带 `error.metadata.provider_name` 的其他 `4xx`；其他非 `200` 状态码）：端点进冷却池，换下一个候选。下游已断开时不冷却。
- **客户端级**（其余 `4xx`）：中止，不冷却，保留状态码透传。

候选耗尽，或没有低于红线的端点（此时不发上游请求），返回本协议的 `503`。

**吞吐 SLA。** 流正常结束后算吞吐，耗时扣除写下游被反压占用的时间，低于路由组阈值一半的端点进冷却池。

## Alternatives considered

- **读到第一个字节就提交。** 落选：第一个字节是 `: OPENROUTER PROCESSING`，之后不能再换端点。
- **按行解析 SSE。** 落选：`event:` 和 `data:` 被拆开，没有 `event:` 行的流认不出类型。
- **清单之外的帧也暂存，只认已知的内容事件。** 落选：上游新增一种内容事件，每个端点都等到首包超时，整个池被冷却。
- **用 `http.Client.Timeout` 限制首包。** 落选：它限制整个请求，长流中途被切断。
- **非流式响应也按 `failover_ttft_ms` 限时。** 落选：整段生成比首包慢，正常回复在每个端点上超时、冷却并重复计费。
- **`Stop()` 不看返回值、不复查 `attemptCtx`。** 落选：定时器已触发、取消还没跑完时首包到达，下游收到 `200` 后流立刻断开。
- **所有 4xx 都冷却并换端点。** 落选：坏请求在每个端点都失败，一次请求冷却整个池。
- **请求体反序列化成结构体再序列化。** 落选：没声明的字段丢失，违反同构透传。

## Consequences

- 单测以 `httptest.Server` 充当 OpenRouter、假时钟触发定时器，经 `http.Handler` 覆盖：握手后停住的流升舱，下游只见到第二个端点的帧；没有 `event:` 行的流；零内容块；提交前的错误帧和 EOF；四级状态码；全部超红线时上游请求数为 0；请求改写；`Stop()` 的两种竞态；慢下游。
- 变异验证：把握手帧算作首包、去掉 `provider_name` 判断、不删 `Accept-Encoding` 或 `x-api-key`、吞吐耗时不扣写下游的时间，各有用例失败。
- 握手帧清单写死在代码里，上游新增的握手事件被当成首包。
- 有无 `provider_name` 的判断依赖 OpenRouter 的错误体格式。
- 下游收不到上游的注释帧和 `ping` 帧。
- 提交之后的失败不换端点、不冷却。
