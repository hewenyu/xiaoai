# Agent Note: nsh Web 产物经 go:embed 内嵌到 /admin，冷却键走查询参数，不走路径

Status: proposed

## Problem

管理台用 `longbridge/nsh`（`--target web`）编写，产物是 HTML、JS 和 `.wasm`。`or-arbiter` 只发布一个二进制，管理台要在二进制里。有四个具体的问题：

- `nsh package --target web` 给每个可压缩的文件多输出 `.gz`、`.br` 两份副本（nsh 0.6.1 实测，`nsh.<hash>.wasm` 4.2 MB，两份副本共 2.5 MB）。
- `index.html` 用相对路径引用资源。浏览器在 `/admin`（没有尾斜杠）下会把它们解析到站点根。
- 浏览器流式编译 `.wasm` 要求 `Content-Type` 是 `application/wasm`；`nsh package` 提示 CSP 需要 `script-src 'self' 'wasm-unsafe-eval'; img-src 'self' blob: data:`。
- 冷却池的键里有 `/`（模型 slug 形如 `author/slug`），放在 URL 路径里要编码成 `%2F`。

另外，路由组的时间窗按 UTC 存，管理员按本地时区填的窗口换算后可能跨 UTC 零点。

## Proposal

**构建。** `Makefile` 的 `web` 目标在 `web/` 下执行：

```sh
nsh package --target web --name admin -o ../internal/webui/dist
```

产物在 `internal/webui/dist/admin/`，打包后删除其中的 `*.gz`、`*.br`。`.gitignore` 忽略这个目录里除 `index.html` 以外的内容；仓库里的 `index.html` 是占位页，没有构建前端时 `go build` 也能成功。

**托管（`internal/webui`）。** `//go:embed all:dist/admin` 内嵌目录，`fs.Sub` 取 `dist/admin` 作根。`Handler()` 挂在 `/admin` 和 `/admin/`：

- `GET /admin` 返回 `307`，`Location: /admin/`。
- 路径以 `.wasm` 结尾时显式设置 `Content-Type: application/wasm`。
- 响应带 `Content-Security-Policy`，值是 `internal/webui/webui.go` 的常量 `contentSecurityPolicy`，其中 `script-src` 含 `'wasm-unsafe-eval'`。

**管理 API（`internal/admin`）。** 契约在 [docs/proxy-and-admin.md](../../../../docs/proxy-and-admin.md)。路由组的 `PUT` 整体替换一条记录，请求体里缺省的字段取默认值。保存设置、路由组之后同步重编译路由表，再返回响应。

**冷却池删除接口。**

```
DELETE /admin/api/cooldowns?key=<URL 编码的冷却键>
DELETE /admin/api/cooldowns/<冷却键的 Base64 RawURL 编码>
```

第一种用 `r.URL.Query().Get("key")` 取回原值。第二种的路径段只含字母、数字、`-` 和 `_`，没有 `/`。

**时间窗。** 前端把本地时区的窗口换算成 UTC。换算后跨 UTC 零点时，拆成两个子窗口提交：`[起点, 24:00)` 和 `[00:00, 终点)`，第二个子窗口的 `utc_days` 顺延一天。

## Alternatives considered

- **`DELETE /admin/api/cooldowns/{key}`，键放在路径里。** 落选：请求保持 `%2F` 编码直达 Go 1.27 的 `ServeMux` 时，`{key}` 能匹配并解码出 `a/b`。但中间的反向代理把 `%2F` 解码成 `/` 之后，路径多出一段，同一个模式返回 `404`；解码出 `//` 或 `..` 时 `ServeMux` 还会清洗路径并重定向。同一个请求直连和经代理时结果不同。查询参数不经过路径匹配和清洗。
- **`PUT` 把请求体合并到已存的路由组上。** 落选：`filters`、`schedule` 是嵌套对象，请求体里省略的子字段会保留旧值，管理员删不掉一个阈值。
- **保存后在后台异步刷新路由表。** 落选：响应返回时路由表还是旧的，保存密钥后紧接着的请求仍是 `503`；刷新的错误也没有地方返回。
- **保留 `.gz`、`.br` 副本，按 `Accept-Encoding` 协商返回。** 落选：每个文件内嵌三份，只有一个管理员使用的后台不需要省这部分传输量。
- **`.wasm` 的类型交给 `mime.TypeByExtension`。** 落选：Go 在 Unix 上会读宿主机的 `mime.types`，结果取决于部署机器。
- **管理台作为独立的静态站点部署。** 落选：违反单二进制，并且多出跨域配置和第二套部署。
- **后端支持跨零点的时间窗。** 落选：`utc_days` 指起点那天还是终点那天有歧义；拆成两个不跨零点的子窗口后，窗口求值只有一种规则。

## Acceptance criteria

- `internal/webui` 的单测通过 `HandlerFS` 注入虚拟文件系统，断言：`GET /admin` 返回 `307` 和 `Location: /admin/`；`GET /admin/` 返回 HTML；`app.wasm` 的 `Content-Type` 是 `application/wasm` 且带 CSP 头；不存在的文件返回 `404`。
- 变异验证：删掉 `.wasm` 分支，`app.wasm` 的用例失败。
- `make web build` 之后 `internal/webui/dist/admin/` 里没有 `.gz`、`.br`；`CGO_ENABLED=0` 的二进制对 `/admin/` 和 `.wasm` 资源返回 `200`。
- 管理 API 单测：键含 `/` 的冷却记录经 `DELETE /admin/api/cooldowns?key=` 删除后不在冷却池里（`internal/admin` 的单测已覆盖）。
- 前端单测：本地 `UTC+8` 的 `06:00–10:00` 提交为 `22:00–24:00` 和 `00:00–02:00` 两个子窗口，第二个的 `utc_days` 比第一个晚一天。

## Risks

- `'wasm-unsafe-eval'` 和 `style-src 'unsafe-inline'` 放宽了 CSP。
- `nsh package` 会覆盖仓库里的占位 `index.html`，`make web` 之后 `git status` 显示它被修改，提交前要还原。
- 拆分后的两个子窗口在界面上要合并显示成一个，否则管理员会看到自己没有填过的窗口。
- nsh 升级后产物的目录结构变化时，清理规则和 `go:embed` 路径要跟着改。
