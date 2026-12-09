# 管理台前端

本文描述 `web/` 的契约：工程结构、它怎样调用管理 API、时间窗的换算规则和测试。理由见 [nsh 产物内嵌与管理 API 契约](../.agents/notes/implemented/architecture/2026-12-08-nsh-web-embed-and-admin-api-contracts.md)，托管它的 `internal/webui` 见 [architecture.md](architecture.md#internalwebui)，管理 API 见 [proxy-and-admin.md](proxy-and-admin.md#internaladmin)。

`web/` 是一个 [longbridge/nsh](https://nsh.dev) 的 TSX 应用，目标平台只有桌面浏览器。写它之前读 `.agents/skills/nsh/SKILL.md` 和 `.agents/skills/nsh-design-guides/SKILL.md`；元素和属性以 `web/.nsh/types` 为准。设计标准、主题 Token 和动效清单在 [web/DESIGN.md](../web/DESIGN.md)。

## 工程结构

| 路径 | 内容 |
|---|---|
| `nsh.json`、`theme.json` | 应用标识 `cc.xiaoai.orarbiter.admin`，`appearance` 固定为 `dark`；`theme.json` 是全部颜色、圆角和字体 Token |
| `App.tsx` | 入口：锁屏或三个页面的外壳 |
| `Gallery.tsx` | 第二个入口，展示 `src/ui/` 的每个控件；不进 `make web` 的产物 |
| `src/api/` | `types.ts` 是管理 API 的 JSON 类型，`client.ts` 的 `createClient` 发请求 |
| `src/store.ts` | 全部共享状态和改动它的函数 |
| `src/ui/` | 在 `nsh/base` 之上带样式的控件。页面只从这里取控件，不直接导入 `nsh/base`，不写颜色和圆角 |
| `src/pages/` | 页面和它们的组成部分；`groupForm.ts` 是路由组表单的校验和请求体换算 |
| `src/utils/` | 纯函数：`schedule.ts`（时间窗换算）、`pricing.ts`（红线价格）、`format.ts` |
| `src/icons/` | Lucide 的 SVG 图标 |
| `testing/` | 测试用的管理 API 替身 `FakeBackend` 和种子数据 |

## 调用管理 API

- **地址。** `apiBaseFor(页面地址)`（`src/store.ts`）：页面地址的路径以 `/admin` 开头时取同源的 `/admin/api`，否则取 `http://127.0.0.1:8090/admin/api`。锁屏上的"管理 API 地址"可以改它。
- **登录。** `login` 用 `Authorization: Bearer <密码>` 请求 `GET /settings`，`200` 进入管理台，`401` 停在锁屏并显示原因。密码只在内存里，刷新页面要重新输入。
- **会话中的 `401`。** 服务器对任何请求返回 `401` 时清空已载入的数据并退回锁屏。退出登录同样清空。
- **跨会话的响应。** 退出或重新登录之前发出、之后才返回的响应和错误一律丢弃，不改数据、不报错、不锁屏。删除路由组要等服务器回 `deleted: true` 才从列表里去掉。
- **同一会话里的先后。** 载入路由组期间本会话新建、修改、删除、启停或拉黑过路由组时，返回的旧列表不写回。同一路由组连按启停开关，只有最后一次的结果和报错生效。连续载入看板时，被新快照取代的那次失败不出横幅。在路由组返回前改为新建或关掉抽屉时，“编辑…”不再打开抽屉。登录后首次载入路由组期间改过路由组时，重新载入一次。
- **请求替换。** `createClient` 的 `transport` 选项替换全局 `fetch`。

三个页面和它们调用的接口：

| 页面 | 接口 |
|---|---|
| 实时看板 | `GET /pools/live` 和 `GET /logs`（进入时、每 5 秒、每次操作之后）；`POST /refresh`；`DELETE /cooldowns?key=`；`POST /groups/{id}/block-provider`，请求体的 `provider` 是该行的 `provider_tag` |
| 路由组规则 | `GET /groups`；`POST /groups`；`PUT /groups/{id}`；`DELETE /groups/{id}` |
| 全局设置 | `PUT /settings` |

看板的倒计时不用本机时钟的绝对值：下次轮询的剩余秒数是 `next_poll_at − now`（两者都来自服务器）减去收到响应后经过的时间，关窗和冷却的剩余秒数同理。

### 路由组总是整体提交

`PUT /groups/{id}` 整体替换记录，所以：

- 列表上的启停开关先 `GET /groups` 取最新记录，只改 `enabled`，再把 `payloadOf`（`src/store.ts`）列出的全部字段 `PUT` 回去。
- 点"编辑"时先 `GET /groups`，用最新记录填表单。等待期间这个路由组被启停或删除时不打开抽屉。
- 同一路由组的启停、编辑、拉黑、删除按发起顺序生效：后发起的修改作废先前在途的结果和报错；本会话改过列表后，晚到的旧列表不写回；修改在途时载入的列表不改动这个路由组的开关。修改失败时开关回到服务器最近一次确认的位置（被取代但成功的修改也算确认），编辑的错误由表单显示，其余由横幅报出。
- `payloadOfForm`（`src/pages/groupForm.ts`）从原记录的 `filters`、`schedule` 出发，只覆盖表单里有输入的字段。表单没有输入的字段（`schedule` 顶层的 `utc_days`、`utc_start`、`utc_end`，表单不认识的量化精度）原样带回。
- 留空的阈值、没勾选的量化精度列表、没有时间窗时，对应字段从请求体里去掉。

### 设置里的密钥

"新密钥"输入框的初始值是空串，和 `openrouter_api_key_masked` 无关。留空保存时请求体没有 `openrouter_api_key`；填了才带上去掉首尾空白的值。

## 时间窗换算

`src/utils/schedule.ts` 只用固定的 UTC 偏移（分钟），不处理夏令时。编辑器默认用浏览器当前的偏移，可以换成别的偏移或 `UTC+00:00`。

`localToUtcWindows(windows, offsetMinutes)`：

- 输入的每个窗口是一组星期和 `[start, end)`（当天的分钟数，`end` 取 1 到 1440）。`end` 不大于 `start` 表示延续到次日。
- 每个窗口平移到 UTC 后，相交或相邻的时段合并，再在每个 UTC 零点切开。切出的每段不跨零点，`utc_end` 最大是 `2400`。
- 起止时刻相同的段合并成一个子窗口，`utc_days` 按周日到周六排列。

`UTC+8` 的周一 `06:00–10:00` 得到：

```json
[
  {"utc_days": ["sunday"], "utc_start": 2200, "utc_end": 2400},
  {"utc_days": ["monday"], "utc_start": 0, "utc_end": 200}
]
```

`utcToLocalWindows(windows, offsetMinutes)` 是逆运算：平移到本地时区后合并相交或相邻的时段，所以在 UTC 零点两侧首尾相接的两个子窗口显示成一个窗口；合并后长度不到一天的时段即使跨本地零点也保持一个窗口。`utc_days` 缺省表示每天，`utc_end` 缺省或为 `0` 表示 `2400`。

`valid_from`、`valid_until` 在界面上写成所选时区的 `YYYY-MM-DD HH:MM`，由 `zonedToUnix`、`unixToZoned` 与 Unix 秒互换。

## 红线价格

编辑器里显示的两组价格由 `redLine`（`src/utils/pricing.ts`）算出，`fee_multiplier` 取已载入的全局设置：

```
折后最高允许的含费单价 = baseline × max_discount_ratio
OpenRouter 裸价上限     = baseline × max_discount_ratio ÷ fee_multiplier
```

## 测试

`cd web && nsh test`（`make test-web`）无头运行全部 `*.test.ts(x)`：

| 文件 | 覆盖 |
|---|---|
| `src/utils/schedule.test.ts` | 时间窗换算和逆运算，含 `UTC+8`、`UTC-8`、半小时时区和逐时刻的等价检查 |
| `src/pages/groupForm.test.ts` | 表单与请求体的往返、校验 |
| `src/store.test.ts` | 会话切换、同会话内并发的载入、启停、编辑、拉黑、删除谁先谁后，启停和删除失败的回滚 |
| `Gallery.test.tsx` | `src/ui/` 每种控件的按压、切换、下拉、抽屉 |
| `App.test.tsx` | 从登录到三个页面的完整操作，断言发给管理 API 的方法、路径、请求头和请求体 |

`App.test.tsx` 用 `open` 的 `network` 选项把请求交给 `testing/fakeBackend.ts` 的 `FakeBackend`，用 `clock` 选项控制时间。`FakeBackend` 按 `internal/admin/handlers.go` 的语义实现：`PUT` 整体替换并补默认值，密钥只出脱敏串。测试里服务器的 `now` 比浏览器时钟快 73 分钟。
