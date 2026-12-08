# Agent Note: SSE 按完整帧预读后才提交响应，非 200 分四级处理，不把首字节当首包、不冷却客户端 4xx

Status: proposed

## Problem

上游端点慢或出错时，网关要换下一个端点（升舱），并且下游不能察觉。有四个障碍：

- 响应头一旦写给下游就不能再换端点。OpenRouter 在模型出字之前先发 `: OPENROUTER PROCESSING` 注释和 `ping`，Anthropic 流先发 `message_start`。把这些当成首包，首包超时永远不触发。
- `/v1/responses` 的流可能没有 `event:` 行，事件类型只在 `data` 的 JSON 字段 `type` 里。
- 请求体不合法造成的 `400` 如果让端点进冷却池，一个客户端的坏请求就能把整个池打空。
- 下游读得慢时，端点的吞吐会被低估。

## Proposal

全部在 `internal/proxy`。

**请求改写。** 请求体解析成 `map[string]json.RawMessage`，只改写顶层的 `model`、`provider`、`session_id`，删除 `models`、`route`、`fallbacks`，其余字段的原始字节不动。转发前删掉请求头 `Accept-Encoding`、`x-api-key`、`Authorization` 和 Hop-by-Hop 头。

**帧解析。** 按空行切出完整的 SSE 帧再判断类型：有 `event:` 行用它，没有就读 `data` 里的 `type`。整帧丢弃 `: OPENROUTER PROCESSING` 注释帧和 `ping` 帧。`message_start`、`response.created`、`response.in_progress` 是握手帧，原样暂存，不算首包。没有内容块、直接到 `message_stop` 的流是完整的响应，`message_stop` 算首包。

**提交。** 不设置 `http.Client.Timeout`。每次尝试有独立的 `attemptCtx`，`ttftTimer := time.AfterFunc(failover_ttft_ms, cancel)` 只给真首包计时。读到真首包后调用 `ttftTimer.Stop()`：返回 `false` 表示取消函数已经启动，这次尝试按超时处理。返回 `true` 后再检查一次 `attemptCtx.Err()`。两项都通过才写响应头和 `200`，按原顺序回放握手帧，随后边读边 `Flush()`。提交之后由 180 秒空闲读看门狗接管。

**非 200 分四级。**

| 级 | 条件 | 处理 |
|---|---|---|
| 账号级 | `401`、`402` | 中止，不换端点，不冷却 |
| 客户端级 | `400`、`413`、`422`，错误体没有 `provider_name` | 原样透传给下游，不冷却 |
| 请求级 | `404` | 换下一个端点，不冷却 |
| 供应商级 | 供应商故障、超时、`429`、`5xx` | 端点进冷却池，在同一个下游连接上换下一个端点 |

没有可用端点时不发上游请求，直接返回 `503`。

**吞吐 SLA。** 流结束后计算吞吐，耗时里扣除 `w.Write` 被下游反压占用的时间。低于路由组阈值的端点进冷却池。

## Alternatives considered

- **读到上游第一个字节就提交。** 落选：第一个字节是 `: OPENROUTER PROCESSING`，端点卡住时响应头已经发出，不能再换。
- **按行解析 SSE。** 落选：`event:` 和 `data:` 分在两行，握手帧会被拆开；没有 `event:` 行的 `/v1/responses` 流认不出类型。
- **用 `http.Client.Timeout` 限制首包。** 落选：它限制的是包括读响应体在内的整个请求，长流会在中途被切断。
- **调用 `ttftTimer.Stop()` 但不看返回值、不复查 `attemptCtx`。** 落选：定时器已触发、取消函数还没执行完时首包到达，下游收到 `200` 后流立刻断开。
- **所有 4xx 都冷却并换端点。** 落选：不合法的请求体在每个端点都失败，一次请求冷却整个池。
- **把请求体反序列化成结构体再序列化。** 落选：结构体没有声明的字段会丢失，违反同构透传。

## Acceptance criteria

用进程内的 OpenRouter 替身（`httptest.Server`）测 `internal/proxy` 的 `http.Handler`：

- 上游发 `: OPENROUTER PROCESSING` 和 `message_start` 后停住：超过 `failover_ttft_ms` 后换端点，下游只收到第二个端点的 `message_start`，第一个端点进冷却池。`response.created` 同样覆盖。
- 没有 `event:` 行的 `/v1/responses` 流被识别并提交；零内容块的 `message_stop` 流在首包超时之前提交。
- 提交前的 `event: error`、`response.failed` 触发换端点。
- `400` 且没有 `provider_name` 时，下游收到原始错误体，冷却池为空；`401` 不换端点；`404` 换端点，冷却池为空。
- 全部端点超红线时，上游替身收到 0 个请求，两种协议各返回 `503`。
- 上游收到的请求没有 `Accept-Encoding` 和下游的 `x-api-key`；未知的顶层字段的值逐字节保留；`models`、`route`、`fallbacks` 不存在。
- 下游每次读之间停顿时，端点不因低吞吐进冷却池。
- 变异验证：把握手帧算作首包，第一条用例失败。

## Risks

- 握手帧的清单写死在代码里。上游新增握手事件时，它会被当作首包提前提交。
- 靠有无 `provider_name` 区分客户端错误和供应商错误，依赖 OpenRouter 的错误体格式。
