# Agent Note: nsh Web 产物经 go:embed 内嵌到 /admin，冷却键走查询参数，不走路径

Status: implemented

## Problem

管理台用 `longbridge/nsh`（`--target web`）编写，产物是 HTML、JS 和 `.wasm`。`or-arbiter` 只发布一个二进制，管理台要在二进制里。有五个问题：

- `nsh package --target web` 给每个可压缩的文件多输出 `.gz`、`.br` 两份副本（nsh 0.6.1 的 `nsh.<hash>.wasm` 有 5.0 MB）。
- `index.html` 用相对路径引用资源。浏览器在 `/admin`（没有尾斜杠）下会把它们解析到站点根。
- 浏览器流式编译 `.wasm` 要求 `Content-Type` 是 `application/wasm`；nsh 的页面在 CSP 下需要 `'wasm-unsafe-eval'`。
- 冷却池的键里有 `/`（模型 slug 形如 `author/slug`），放在 URL 路径里要编码成 `%2F`。
- `go:embed` 的目录在没有构建前端的机器上也要存在，否则 `go build` 失败；而 `nsh package` 会重写输出目录里的 `index.html`。

路由组的时间窗按 UTC 存，管理员按本地时区填的窗口换算后可能跨 UTC 零点。

## Decision

**构建。** `make web` 在 `web/` 下先 `nsh check`，再 `nsh package --target web --name admin -o ../internal/webui/dist`，产物在 `internal/webui/dist/admin/`，打包后删除其中的 `*.gz`、`*.br`。仓库只跟踪空文件 `internal/webui/dist/.gitkeep`，`.gitignore` 忽略 `dist/` 里的其他内容，`make web` 不改动任何被跟踪的文件。

**托管（`internal/webui`）。** `//go:embed all:dist` 内嵌整个 `dist/`。`dist/admin/index.html` 存在时托管 `dist/admin`，否则托管另一份内嵌的占位页 `placeholder/index.html`。`Handler()` 挂在 `/admin` 和 `/admin/`：

- `GET /admin` 返回 `307`，`Location: /admin/`。
- 路径以 `.wasm` 结尾时显式设置 `Content-Type: application/wasm`。
- 响应带 `Content-Security-Policy`，值是 `internal/webui/webui.go` 的常量 `contentSecurityPolicy`。

**管理 API（`internal/admin`）。** 契约在 [docs/proxy-and-admin.md](../../../../docs/proxy-and-admin.md)。路由组的 `PUT` 整体替换一条记录，所以前端每次提交完整的路由组（[docs/admin-console.md](../../../../docs/admin-console.md)）。保存设置、路由组之后同步重编译路由表，再返回响应。

**冷却池删除接口。**

```
DELETE /admin/api/cooldowns?key=<URL 编码的冷却键>
DELETE /admin/api/cooldowns/<冷却键的 Base64 RawURL 编码>
```

前端用第一种。第二种的路径段只含字母、数字、`-` 和 `_`。

**时间窗。** 前端的 `web/src/utils/schedule.ts` 把按固定 UTC 偏移填写的窗口换算成 UTC。换算后跨 UTC 零点时，拆成 `[起点, 24:00)` 和 `[00:00, 终点)` 两个子窗口，第二个的 `utc_days` 顺延一天。读回时把在 UTC 零点两侧首尾相接的子窗口合并成一个本地窗口显示。

## Alternatives considered

- **占位页放在 `dist/admin/index.html` 并入库。** 落选：`nsh package` 会覆盖它，`make web` 之后它在 `git status` 里是被修改的文件。
- **占位页用 `testing/fstest.MapFS` 在内存里构造。** 落选：产品代码会导入 `testing`。
- **`DELETE /admin/api/cooldowns/{key}`，键放在路径里。** 落选：反向代理把 `%2F` 解码成 `/` 之后路径多出一段，同一个模式返回 `404`；解码出 `//` 或 `..` 时 `ServeMux` 还会清洗路径并重定向。查询参数不经过路径匹配和清洗。
- **`PUT` 把请求体合并到已存的路由组上。** 落选：`filters`、`schedule` 里省略的子字段会保留旧值，管理员删不掉一个阈值。
- **保存后在后台异步刷新路由表。** 落选：响应返回时路由表还是旧的，保存密钥后紧接着的请求仍是 `503`；刷新的错误没有地方返回。
- **保留 `.gz`、`.br` 副本，按 `Accept-Encoding` 协商返回。** 落选：每个文件内嵌三份，只有管理员使用的后台不需要省这部分传输量。
- **`.wasm` 的类型交给 `mime.TypeByExtension`。** 落选：Go 在 Unix 上会读宿主机的 `mime.types`，结果取决于部署机器。
- **管理台作为独立的静态站点部署。** 落选：违反单二进制，多出跨域配置和第二套部署。
- **后端支持跨零点的时间窗。** 落选：`utc_days` 指起点那天还是终点那天有歧义；拆成两个不跨零点的子窗口后，窗口求值只有一种规则。
- **时间窗按 IANA 时区填写并跟随夏令时。** 落选：存下来的是固定的 UTC 时刻，夏令时切换后本地时间偏一小时，界面却显示成没变。

## Consequences

- 没装 nsh 时 `go build`、`go test ./...` 照常通过，二进制托管占位页；`make web build` 之后托管管理台，`git status --porcelain` 没有输出。
- `internal/webui` 的单测向 `HandlerFS` 和 `builtOrPlaceholder` 注入虚拟文件系统，覆盖两种状态；删掉 `.wasm` 分支，`app.wasm` 的用例失败。
- `'wasm-unsafe-eval'` 和 `style-src 'unsafe-inline'` 放宽了 CSP。
- 前端的 `nsh test` 断言 `UTC+8` 的 `06:00–10:00` 提交为 `22:00–24:00` 和 `00:00–02:00` 两个子窗口，重新打开时显示成一个窗口。
- nsh 升级后产物的目录结构变化时，清理规则和 `go:embed` 路径要跟着改；CI 的 `web` job 固定了 nsh 的版本和校验和，升级时一起改。
