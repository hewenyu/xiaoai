# 架构

本文描述当前 commit 里已经存在的模块、HTTP 路由、构建契约、环境变量、治理门禁和 CI。

## 模块

| 路径 | 职责 |
|---|---|
| `cmd/or-arbiter` | 进程入口：读环境变量、装配路由、监听、优雅关停 |
| `internal/webui` | 托管内嵌的管理台静态文件 |
| `web/` | 管理台前端（`longbridge/nsh` 的 TSX 应用），`make web` 把它打包进 `internal/webui/dist/admin/` |
| `internal/config` | 解析环境变量；密钥的定长摘要常量时间比较；解析和拼出 `Authorization: Bearer` 头 |
| `internal/store` | SQLite 持久化：设置项和路由组 |
| `internal/openrouter` | `/endpoints` 客户端、分时价格求值、`max_price` 计算 |
| `internal/router` | 内存路由表快照、选路排序、冷却池、会话粘性、审计日志 |
| `internal/proxy` | `/v1/messages`、`/v1/responses` 的同构透传、SSE 预读与升舱、`/v1/models` |
| `internal/admin` | 管理 API `/admin/api/*` |

`config`、`store`、`openrouter`、`router` 的契约在 [pricing-and-routing.md](pricing-and-routing.md)，`proxy`、`admin` 的在 [proxy-and-admin.md](proxy-and-admin.md)，`web/` 的在 [admin-console.md](admin-console.md)。`internal/proxy` 不导入 `internal/store`。

`go.mod` 的模块路径是 `github.com/hewenyu/xiaoai`。直接依赖只有纯 Go 的 SQLite 驱动 `modernc.org/sqlite`，`CGO_ENABLED=0` 下可以构建。

### `cmd/or-arbiter`

`run()` 用 `config.Load(os.Getenv)` 读环境变量，缺少必填变量时返回错误，进程退出。

`newApp(ctx, cfg, openRouterBaseURL, clock)` 依次：`store.Open` 打开数据库；用 `openrouter.NewClient` 构造 `router.New`，轮询的错误写进程日志；调用 `router.Start`，它返回的错误只写日志，`openrouter_api_key` 为空时进程照常启动；在一个 `http.ServeMux` 上注册全部路由。路由器、代理和管理 API 共用 `clock`，`run()` 传入 `router.SystemClock()`。

`newServer()` 返回的 `http.Server` 的 `ReadHeaderTimeout` 是 10 秒，不设 `ReadTimeout` 和 `WriteTimeout`。

进程收到 `SIGINT` 或 `SIGTERM` 后调用 `http.Server.Shutdown`，最多等 15 秒让在途请求结束，然后依次调用 `router.Close` 和 `store.Close`。第二次收到信号时按系统默认行为立即退出。

### `internal/webui`

两个 `go:embed` 把文件内嵌进二进制：

- `//go:embed all:dist`：`internal/webui/dist/`。仓库只跟踪空文件 `dist/.gitkeep`，`.gitignore` 忽略其中的其他内容；`make web` 把管理台写进 `dist/admin/`。
- `//go:embed placeholder/index.html`：占位页。

函数：

- `Handler()` 返回托管管理台的处理器：内嵌的 `dist/admin/index.html` 存在时托管 `dist/admin/`，否则托管占位页（`builtOrPlaceholder`）。
- `HandlerFS(fsys fs.FS)` 行为相同，静态文件取自 `fsys`，测试用它注入虚拟文件。

处理器的行为：

- 只接受 `GET` 和 `HEAD`，其他方法返回 `405` 和 `Allow: GET, HEAD`。
- `/admin`（没有尾斜杠）返回 `307`，`Location` 是 `/admin/`，查询串保留。
- 其他路径去掉 `/admin` 前缀后交给 `http.FileServerFS`。目录请求返回其中的 `index.html`，不存在的文件返回 `404`。
- 路径以 `.wasm` 结尾时设置 `Content-Type: application/wasm`。
- 除 `307` 和 `405` 外的响应都带 `Content-Security-Policy`，值是常量 `contentSecurityPolicy`（`internal/webui/webui.go`）。

## HTTP 路由

| 模式 | 响应 |
|---|---|
| `GET /healthz` | `200`，`Content-Type: application/json`，响应体 `{"status":"ok"}` |
| `POST /v1/messages`、`POST /v1/responses`、`GET /v1/models` | `internal/proxy`，见 [proxy-and-admin.md](proxy-and-admin.md#internalproxy) |
| `/admin/api/` | `internal/admin`，见 [proxy-and-admin.md](proxy-and-admin.md#internaladmin) |
| `/admin`、`/admin/` | `internal/webui` 的处理器 |

其他路径返回 `404`。

## 环境变量

| 变量 | 默认值 | 含义 |
|---|---|---|
| `LISTEN_ADDR` | `:8090` | HTTP 监听地址 |
| `DB_PATH` | `./arbiter.db` | SQLite 数据库文件路径 |
| `INTERNAL_API_KEY` | 无，必填 | 下游调用网关用的密钥 |
| `ADMIN_PASSWORD` | 无，必填 | 管理台密码 |

四个变量的解析和必填校验在 `internal/config.Load`。OpenRouter 的密钥不是环境变量，它是 `settings` 表的 `openrouter_api_key`，经 `PUT /admin/api/settings` 写入。

## 构建契约

- Go 版本由 `go.mod` 的 `go 1.27.3` 声明。
- `make build` 以 `CGO_ENABLED=0` 和 `-trimpath -ldflags "-s -w"` 构建，产物是 `dist/local/or-arbiter`。`VERSION` 经 `-X main.version` 写入二进制，默认 `dev`，启动日志打印它。
- `make web` 需要 `nsh`（`NSH` 变量指定命令，默认 `nsh`；CI 用 0.6.1）。它删除 `internal/webui/dist/admin/`，在 `web/` 下运行 `nsh check` 和 `nsh package --target web --name admin -o ../internal/webui/dist`，再删除产物里的 `*.gz`、`*.br`。不运行它时 `make build` 的二进制托管占位页；`make web build` 的二进制托管管理台。
- `make test` 运行 `go vet ./...`、`go test -race ./...` 和 `make test-web`（`cd web && nsh test`）。`go test -race` 在 Linux 上要求 cgo，`Makefile` 在 Linux 上给这条命令设 `CGO_ENABLED=1`，在 macOS 上设 `CGO_ENABLED=0`。
- `make lint` 运行 `make lint-docs`、`go mod tidy -diff`、`go vet ./...` 和 `make lint-web`（`cd web && nsh check`）。
- `make clean` 删除 `dist/`、`internal/webui/dist/admin/` 和 `web/.nsh/out/`。

## 治理门禁

`make lint-docs` 依次运行 `scripts/governance/` 下的五个脚本，任何一个失败就停止。脚本只用 Node 内置模块。

| 脚本 | 检查 | 配置 |
|---|---|---|
| `verify-doc-budgets.mjs` | 文档字数不超过上限 | `doc-budgets.manifest.json` |
| `verify-agent-notes.mjs` | 决策记录的路径、状态行和必需章节 | — |
| `verify-md-links.mjs` | Markdown 相对链接和锚点能解析（不扫描 `.claude/skills/`、`.agents/skills/`） | — |
| `docs-context.mjs --check` | 归属配置引用的文件存在，每个归属至少匹配一个文件 | `docs-ownership.manifest.json` |
| `ratchet-baseline.mjs` | 正则门禁没有新的匹配 | `ratchet.config.json`、`ratchet.baseline.json` |

`ratchet.config.json` 有三条规则，`ratchet.baseline.json` 里它们的记录都是空的：

| 规则 | 扫描范围 | 禁止 |
|---|---|---|
| `no-sqlite-foreign-keys` | `internal/store/**` | `FOREIGN KEY`、`REFERENCES`；把 `foreign_keys` 设为 `1`、`on`、`true`（`foreign_keys = 值` 和 `foreign_keys(值)` 两种写法）。整文件匹配，不区分大小写 |
| `no-dataplane-disk-or-db` | `internal/proxy/**`、`internal/router/**`，不含 `*_test.go` | 用双引号或反引号导入 `internal/store`、`database/sql`、`modernc.org/sqlite` 或它们的子包；调用规则 `pattern` 列出的 `os` 文件系统函数（打开、创建、读写、目录、删除、改名、`Stat`、权限、链接、`DirFS`），按函数名前缀匹配 |
| `no-raw-constant-time-compare` | `cmd/**`、`internal/**`，不含 `internal/config/**` 和 `*_test.go` | 导入 `crypto/subtle`（带不带别名都算）；标识符 `ConstantTimeCompare` |

前两条规则带 `allowEmpty: true`：扫描范围内没有文件时不报错。采用这些门禁的原因见[决策记录](../.agents/notes/implemented/process/2026-12-08-dsh-osc-governance-and-kiln-ci.md)。

## CI

`.kiln/workflows/ci.yml` 在推送到 `master`、PR 和手动触发时运行，四个 job 都在 `linux/arm64` 的容器里执行，镜像固定 digest：

| job | 镜像 | 命令 |
|---|---|---|
| `governance` | Node | `make lint-docs` |
| `test` | Go | `go mod tidy -diff`、`go vet ./...`、`CGO_ENABLED=1 go test -race ./...` |
| `web` | Go | 下载 `env` 里固定版本的 nsh 发行包并校验 SHA-256，`make lint-web test-web web`，输出 `internal/webui/dist/admin/` |
| `build` | Go | 取 `web` 的输出放到 `internal/webui/dist/admin/`，`make build VERSION=<commit sha>`、`sha256sum dist/local/or-arbiter`，输出 `dist/local/` |

`web` job 的输入只有 `Makefile` 和 `web/`。`test` job 不依赖 `web`，它的 Go 测试对着占位页运行。

`.kiln/merge.yml` 规定 squash 合并，要求 `ci/governance`、`ci/test`、`ci/web`、`ci/build`、`ai-review` 都通过，通过后自动加入合并队列。

`.kiln/agent/config.yml` 配置 AI 审计：Agent 是 Codex，说明在 `.kiln/agent/review.md`，由 PR 和手动触发。审计用的 Go、Node 版本锁在 `.kiln/runtimes.lock`，由 `kiln runtime lock` 根据 `go.mod` 和 `.node-version` 生成。

## Skills

`.agents/skills/` 和 `.claude/skills/` 各有一份相同的第三方 skill，来源和 commit 记在 `skills-lock.json`：

| 来源 | skill |
|---|---|
| `hewenyu/dsh-osc` | `sustainable-engineering`、`doc-stewardship`、`unslop`、`adversarial-review` |
| `longbridge/nsh` | `nsh`、`nsh-design-guides` |
