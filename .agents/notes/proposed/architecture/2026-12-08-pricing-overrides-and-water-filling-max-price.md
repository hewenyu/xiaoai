# Agent Note: 分时定价按请求瞬时求值，blended 锁价用三行双向注水，不用抬高单项上限或双填 1.4x

Status: proposed

## Problem

OpenRouter `GET /api/v1/models/{author}/{slug}/endpoints` 返回的低价端点，有几类实际按高价结算：

- 单价 `<= 0` 或 `discount >= 1` 的端点以训练数据为代价，`status != 0` 的不可用。
- `pricing.request > 0` 按次收费，`internal_reasoning` 高于 `completion` 时推理 Token 更贵。
- `pricing.overrides` 按 UTC 时段和星期调价，关窗前几秒的请求按关窗后的价格结算。
- 端点入池后可能涨价，要靠 `provider.max_price` 让 OpenRouter 拒绝涨过红线的端点。
- 红线按含充值手续费的成本定，`/endpoints` 的价格和 `max_price` 都不含它。

`blended` 模式按输入输出 4:1 加权判定红线，`max_price` 只能分别限制两个单价，预算怎样拆决定了误杀还是漏防。

## Proposal

`internal/openrouter` 解析端点并计算入池价，`internal/router` 判定红线，`internal/proxy` 注入 `max_price`。

**端点剔除。** 满足任一条件的端点不入池：`status != 0`；输入或输出单价 `<= 0`；`discount >= 1`；`pricing.request > 0`。

**单位与手续费。** `/endpoints` 的价格是单 Token 美元字符串，乘 $10^6$ 得裸单价 $p_0$、$c_0$（USD / 1M Tokens），$c_0 = \max(\text{completion}, \text{internal\_reasoning})$；价格已是折后价，不再乘 `(1 - discount)`。管理台展示和加权成本排序用含费成本 $p_0 \cdot \text{fee\_multiplier}$、$c_0 \cdot \text{fee\_multiplier}$，设置项 `fee_multiplier` 大于 0，默认 `1.055`。`max_price` 校验不含手续费的裸单价，所以路由组基准原价 $P_{\text{base,in}}$、$P_{\text{base,out}}$（USD / 1M Tokens）和最高折扣率红线 $d \in (0, 1]$ 先折算成裸价红线上限：

$$K_{\text{in}} = \frac{P_{\text{base,in}} \times d}{\text{fee\_multiplier}},\qquad K_{\text{out}} = \frac{P_{\text{base,out}} \times d}{\text{fee\_multiplier}}$$

此后入池比较和 `max_price` 都用裸价 USD / 1M Tokens，结果直接下发，不再乘除 `fee_multiplier`。

**分时窗口。** 按 OpenRouter OpenAPI 的 `PricingOverride` 对瞬时 `t` 求值，`UTCStart`、`UTCEnd` 声明为 `*int`（`HHMM`）：

- 星期：`utc_days` 为空或缺省时全周生效，否则匹配 `t.UTC().Weekday()`。
- 时段：`UTCStart`、`UTCEnd` 都是 `nil` 时全天生效。否则缺省的 `UTCStart` 取 `0`，`UTCEnd` 为 `nil` 或 `0` 时取 `2400`。`start < end` 匹配 `start <= hhmm < end`；`start > end`（跨 UTC 零点，如 `1630` 到 `30`）匹配 `hhmm >= start || hhmm < end`；`start == end` 是空集。

两个谓词取 `AND`。

**提前关窗。** 端点在 `now` 的价格取 `now` 和 `(now, now + grace_buffer]` 内各分钟整点价格的最大值。`grace_buffer` 是路由组 `schedule_json` 的 `grace_buffer_sec`，默认 15 秒。

**`max_price`。** `strict` 模式的入池条件是 $p_0 \le K_{\text{in}}$、$c_0 \le K_{\text{out}}$，下发 $K_{\text{in}}$、$K_{\text{out}}$。`blended` 模式的加权预算 $B = 4K_{\text{in}} + K_{\text{out}}$，单项上限 $C_{\text{in}} = 1.4K_{\text{in}}$、$C_{\text{out}} = 1.4K_{\text{out}}$，入池条件是 $4p_0 + c_0 \le B$、$p_0 \le C_{\text{in}}$、$c_0 \le C_{\text{out}}$，上限按三行计算：

$$S = \max(0, B - 4p_0 - c_0)$$

$$M_c' = \min(C_{\text{out}}, c_0 + S/2),\quad M_p = \min(C_{\text{in}}, (B - M_c')/4)$$

$$M_c = \min(C_{\text{out}}, B - 4M_p)$$

下发 `{"prompt": M_p, "completion": M_c, "request": 0}`。余量 $S$ 先分一半给输出，被 $C_{\text{out}}$ 截住的回到输入；输入被 $C_{\text{in}}$ 截住时，第三行把剩下的还给输出。

## Alternatives considered

- **`blended` 模式把 `max_prompt` 固定为 $K_{\text{in}}$。** 落选：输入高于 $K_{\text{in}}$ 的偏科端点入池时合格，请求时被 `max_price` 拒绝，`blended` 退化成 `strict`。
- **两项都填 $C_{\text{in}}$、$C_{\text{out}}$。** 落选：两个单价同时涨到上限时加权成本是 $1.4B$，红线被突破 40%。
- **红线不除 `fee_multiplier`，或注水后再除一次。** 落选：前者含费成本超红线 5.5%，后者误杀合格端点。
- **不做 `grace_buffer` 采样。** 落选：关窗前几秒的请求按关窗后的价格计费。
- **`UTCStart`、`UTCEnd` 用 `int`。** 落选：零值分不清缺省和显式的 `0`，只写 `utc_days` 的 override 成了零长度窗口。

## Acceptance criteria

- 表驱动单测：四类剔除条件各一例；`internal_reasoning > completion` 时 $c_0$ 取前者；带 `discount` 的单价不被二次打折。
- `fee_multiplier` 单测：基准原价 `10`、$d = 0.5$、`fee_multiplier = 1.055` 时 $K_{\text{in}} = 5 / 1.055$；裸价等于 $K_{\text{in}}$ 的端点入池，略高的不入池；`strict` 下发的 `max_price.prompt` 等于 $K_{\text{in}}$。
- 分时窗口单测：只有 `utc_days` 的 override 全天生效，没有 `utc_days` 的每天生效；`utc_end: 0` 的窗口在 `23:59` 生效；`1630..30` 在 `16:30`、`23:59`、`00:29` 生效，在 `00:30`、`16:29` 不生效；`now` 距关窗 10 秒时取关窗后的高价，距 20 秒时取窗内价。
- `blended` 单测对合格端点断言 $4M_p + M_c \le B$、$p_0 \le M_p \le C_{\text{in}}$、$c_0 \le M_c \le C_{\text{out}}$，覆盖 $C_{\text{out}}$ 截断、$C_{\text{in}}$ 截断和 $S = 0$。
- 变异验证：删掉第三行、把 $S/2$ 改成 $S$、去掉除以 `fee_multiplier`、把跨零点的 `||` 改成 `&&`，各有断言失败。
- 注入的 `max_price` 恒带 `"request": 0`。

## Risks

- `grace_buffer` 让即将涨价的端点提前按高价处理，关窗前少赚差价。
- OpenRouter 改变 `overrides` 的形状、`max_price` 的语义或手续费率时，锁价静默失效，单测发现不了。
- 公式假设输入输出权重固定为 4:1，真实比例偏离时实际折数偏离红线。
