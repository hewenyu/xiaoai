# Agent Note: 分时定价按请求瞬时求值，blended 锁价用三行双向注水，不用抬高单项上限或双填 1.4x

Status: proposed

## Problem

OpenRouter `GET /api/v1/models/{author}/{slug}/endpoints` 返回的端点价格里有几类会让"低价"端点实际按高价结算的情况：

- 免费或接近免费的端点（单价 `<= 0`、`discount >= 1`）通常以训练数据为代价，`status != 0` 的端点不可用。
- `pricing.request > 0` 按次收费，`internal_reasoning` 高于 `completion` 时推理 Token 更贵，两者都不体现在输入输出单价里。
- `pricing.overrides` 按 UTC 时段和星期调价。请求在窗口关闭前几秒发出，会按关窗后的价格结算。
- 入池时合格的端点，在请求发出到结算之间可能涨价。网关需要随请求下发 `provider.max_price`，让 OpenRouter 拒绝涨过红线的端点。

`blended` 模式按输入输出 4:1 加权判定红线。`max_price` 只能分别限制两个单价，怎样把一个加权预算拆成两个上限，决定了是误杀还是漏防。

## Proposal

`internal/openrouter` 解析端点并计算入池价，`internal/router` 判定红线，`internal/proxy` 注入 `max_price`。

**端点剔除。** 满足任一条件的端点不入池：`status != 0`；输入或输出单价 `<= 0`；`discount >= 1`；`pricing.request > 0`。

**有效单价。** 输出单价取 `bare_out = max(completion, internal_reasoning)`。`/endpoints` 返回的单价已经是折后价，不再乘 `(1 - discount)`。

**分时窗口。** `overrides` 的 `UTCStart`、`UTCEnd` 声明为 `*int`（`HHMM`）：`nil` 表示全天，`UTCEnd` 为 `0` 表示 `24:00`。一条 override 生效的条件是 `utc_days` 包含瞬时 UTC 的星期，并且瞬时 UTC 的 `HHMM` 落在 `[UTCStart, UTCEnd)`，两个条件按 `AND` 求值。

**提前关窗。** 端点在时刻 `now` 的价格，取 `now` 和 `(now, now + grace_buffer]` 内每个分钟整点上的价格的最大值。`grace_buffer` 来自设置项 `grace_buffer_sec`，默认 15 秒。

**`max_price`。** 记路由组红线换算出的单项上限为 $K_{\text{in}}$、$K_{\text{out}}$，端点当前单价为 $p_0$、$c_0$。`strict` 模式下发 $K_{\text{in}}$、$K_{\text{out}}$。`blended` 模式的加权预算 $B = 4K_{\text{in}} + K_{\text{out}}$，单项上限 $C_{\text{in}} = 1.4K_{\text{in}}$、$C_{\text{out}} = 1.4K_{\text{out}}$，入池条件是 $4p_0 + c_0 \le B$、$p_0 \le C_{\text{in}}$、$c_0 \le C_{\text{out}}$，上限按三行计算：

$$S = \max(0, B - 4p_0 - c_0)$$

$$M_c' = \min(C_{\text{out}}, c_0 + S/2),\quad M_p = \min(C_{\text{in}}, (B - M_c')/4)$$

$$M_c = \min(C_{\text{out}}, B - 4M_p)$$

下发 `{"prompt": M_p, "completion": M_c, "request": 0}`。余量 $S$ 先分一半给输出；输出被 $C_{\text{out}}$ 截住时，剩下的回到输入；输入被 $C_{\text{in}}$ 截住时，第三行把剩下的还给输出。公式的全部输入用同一个单位和口径。

## Alternatives considered

- **`blended` 模式把 `max_prompt` 固定为 `strict` 的单项上限 $K_{\text{in}}$。** 落选：输入单价高于 $K_{\text{in}}$、输出单价远低于 $K_{\text{out}}$ 的偏科端点，加权后在红线内，入池时合格，却在请求时被 OpenRouter 按 `max_price` 拒绝，`blended` 模式退化成 `strict`。
- **两项都填 1.4x 单项上限 $C_{\text{in}}$、$C_{\text{out}}$。** 落选：两个单价同时涨到上限时加权成本是 $1.4B$，`max_price` 不拦，红线被突破 40%。单项上限只能限制偏科的程度，不能代替加权预算。
- **按入池时的价格结算，不做 `grace_buffer` 采样。** 落选：关窗前几秒发出的请求按关窗后的价格计费，快照里的价格已经过期。
- **`UTCStart`、`UTCEnd` 用 `int`。** 落选：零值分不清"字段缺省（全天）"和"显式的 `0`"，周末只写 `utc_days` 的 override 会被解析成零长度窗口。

## Acceptance criteria

- 表驱动单测覆盖：四类剔除条件各一例；`internal_reasoning > completion` 时输出单价取前者；带 `discount` 的端点单价不被二次打折。
- 分时窗口单测覆盖：只有 `utc_days`、没有 `utc_start`/`utc_end` 的 override 全天生效；`utc_end: 0` 的窗口在 `23:59` 生效；`now` 距关窗 10 秒时取到关窗后的高价，距关窗 20 秒时取到窗内价。
- `blended` 单测对合格端点断言 $4M_p + M_c \le B$、$M_p \ge p_0$、$M_c \ge c_0$、$M_p \le C_{\text{in}}$、$M_c \le C_{\text{out}}$，并覆盖 $C_{\text{out}}$ 截断、$C_{\text{in}}$ 截断、$S = 0$ 三种情况。
- 变异验证：删掉第三行（直接下发 $M_c'$）或把 $S/2$ 改成 $S$，上面的断言至少有一条失败。
- 注入的 `max_price` 恒带 `"request": 0`。

## Risks

- `grace_buffer` 内取最大值会把即将涨价的端点提前按高价处理，关窗前的最后一段时间少赚差价。
- OpenRouter 改变 `overrides` 字段的形状或 `max_price` 的语义时，剔除和锁价会静默失效，单测发现不了。
- 公式假设输入输出权重固定为 4:1。真实请求的比例偏离很多时，单次请求的实际加权成本会高于或低于 $B$ 对应的折数。
