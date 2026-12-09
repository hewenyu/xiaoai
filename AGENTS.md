# or-arbiter

`or-arbiter` 是 OpenRouter 二级智能算力套利网关：只把请求转给进货价低于路由组折扣红线的 OpenRouter 端点。Go 模块 `github.com/hewenyu/xiaoai`，产物是单个二进制 `or-arbiter`。

本文件是 AI 工具和人共用的唯一项目说明（`CLAUDE.md` 只有一行 `@AGENTS.md`）。每条规则一到三行，细节在它链接的文档里。

## 1. 先读什么

| 要做的事 | 读 |
|---|---|
| 已有的模块、路由、构建契约、环境变量、门禁 | [docs/architecture.md](docs/architecture.md) |
| 改配置解析、存储、定价或选路 | [docs/pricing-and-routing.md](docs/pricing-and-routing.md)，理由在[存储与选路](.agents/notes/implemented/architecture/2026-12-08-two-tier-cluster-anchor-routing-and-sqlite-dsn.md)和[分时定价与三行注水 `max_price`](.agents/notes/implemented/architecture/2026-12-08-pricing-overrides-and-water-filling-max-price.md) 两篇决策记录 |
| 改代理或管理 API | [docs/proxy-and-admin.md](docs/proxy-and-admin.md)，理由在 [SSE 整帧预读升舱与非 200 四级分类](.agents/notes/implemented/architecture/2026-12-08-sse-frame-preread-failover-and-4xx-isolation.md) |
| 改管理台前端（`web/`）或它的内嵌托管 | [docs/admin-console.md](docs/admin-console.md)、[web/DESIGN.md](web/DESIGN.md)，理由在 [nsh 产物内嵌与管理 API 契约](.agents/notes/implemented/architecture/2026-12-08-nsh-web-embed-and-admin-api-contracts.md) |
| 写文档 | [docs/AGENTS.md](docs/AGENTS.md) |
| 为什么这样设计、否决过什么 | [.agents/notes/](.agents/notes/README.md) |
| 审计标准（也是写代码的标准） | [.kiln/agent/review.md](.kiln/agent/review.md) |
| nsh 的写法和设计规则 | `.agents/skills/nsh/SKILL.md`、`.agents/skills/nsh-design-guides/SKILL.md`；元素和属性以 `web/.nsh/types` 为准 |
| 进行中的工作 | `gh issue list` |

四篇架构决策记录都在 `.agents/notes/implemented/architecture/`。新模块的设计先写进 `.agents/notes/proposed/architecture/`，实现时逐条对照，交付后迁入 `implemented/` 并把行为写进 `docs/`。

## 2. 架构红线

改动不能违反这些红线。要改先和用户确认，再写决策记录。

- **单二进制。** `CGO_ENABLED=0` 构建，不引入需要 cgo 的依赖；管理台静态文件经 `go:embed` 内嵌。
- **SQLite WAL，不用外键。** 存储用纯 Go 的 `modernc.org/sqlite`，DSN 固定 `journal_mode(WAL)` 和 `foreign_keys(0)`；表之间的关联由应用层维护。门禁 `no-sqlite-foreign-keys`。
- **数据面零磁盘、零数据库 I/O。** `internal/proxy`、`internal/router` 只读内存快照，不导入 `internal/store`、`database/sql`，不调用 `os` 的文件函数。门禁 `no-dataplane-disk-or-db`。
- **超红线立即 `503`，不原价回退。** 没有低于红线的可用端点时不发上游请求，直接返回 `503`；任何路径都不把请求按原价转给 OpenRouter。
- **双协议同构透传，不做转换。** Anthropic `/v1/messages` 和 OpenAI `/v1/responses` 各走各的上游接口，请求体只改写顶层路由字段，不在两种协议之间互转。
- **鉴权比较走定长摘要。** 密钥两侧先取 SHA-256 再做常量时间比较，比较函数只放在 `internal/config`。门禁 `no-raw-constant-time-compare`。

三条门禁的规则在 `scripts/governance/ratchet.config.json`，基线为空。

## 3. 常用命令

```sh
make web         # 需要 nsh：把 web/ 打包进 internal/webui/dist/admin/
make build       # CGO_ENABLED=0，产物 dist/local/or-arbiter
make test        # go vet + go test -race + make test-web
make lint        # make lint-docs + go mod tidy -diff + go vet + make lint-web
make lint-docs   # 字数预算、决策记录格式、链接、文档归属、Ratchet 门禁
go test -race -run '<测试名>' ./<包>/
cd web && nsh test <文件>.test.tsx --filter '<测试名>'
```

## 4. 四层文档归属

一个事实只写在一处，别处链接过去（[docs/AGENTS.md](docs/AGENTS.md)）。

| 层 | 放什么 |
|---|---|
| `AGENTS.md` | 每次会话都要遵守的规则 |
| `docs/` | 当前 commit 已存在的事实：模块、契约、环境变量、门禁；不写计划 |
| `.agents/notes/` | 决定的原因和被否决的方案；未实现模块的设计在 `proposed/` |
| 检查（`scripts/governance/`、测试、CI） | 能机械判断的规则 |

## 5. 约定

- **设计之前先搜决策记录。** `rg -l -i "<模块或概念>" .agents/notes/{implemented,rejected,proposed} | xargs head -n 3`。不重提 `rejected/` 的方案，除非有胜过记录理由的新证据。
- **非平凡的决定写决策记录**，和改动放在同一个 PR（[门槛与格式](.agents/notes/README.md)）。
- **行为变了，同一个改动里更新 `docs/`。** `node scripts/governance/docs-context.mjs --base master` 列出要核对的文档。
- **默认不写注释。** 代码难懂就改代码；约束写进类型、测试或 Ratchet 规则；契约放 `docs/`，理由放决策记录。
- **新门禁要证明会失败。** 构造一处违规，确认 `make lint-docs` 退出码为 1，再还原。
- **不放宽检查。** 不提高字数上限，不删 Ratchet 规则，不手改 `ratchet.baseline.json`；确需调整时在 PR 中说明理由。
- **只模拟外部边界**（OpenRouter、时钟）。验证走真实入口：`net/http` 处理器、编译出的二进制。
- **改动面等于评审面。** 移动、改名、格式化和行为改动分开提交。
- **文档、注释、报错用中文**，写法见 `.agents/skills/unslop/SKILL.md`。

## 6. 改完之前

跑覆盖本次改动的最窄检查，再跑 `make lint`。报告只写实际执行过的命令和退出码。
