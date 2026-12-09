# Agent Note: 用 dsh-osc 四层治理、三条 Ratchet 门禁和 Kiln 自托管 CI，不靠散文规则和 GitHub Actions

Status: implemented

## Problem

`or-arbiter` 由多个 AI 会话分 Issue 开发，每个会话都不带上一个会话的上下文。这个项目有几条违反一次就直接亏钱或破坏部署形态的约束：存储不用外键，数据面不碰磁盘和数据库，超红线不原价回退，产物是一个不依赖 cgo 的二进制。只写在说明文件里的约束没有任何东西执行，新会话会按代码里看到的局部情况做优化，把它们绕过去。

模块的设计在实现之前就评审定稿了。它们如果写进 `docs/`，`docs/` 就同时包含已有的事实和还没有的行为，读的人分不清；如果只留在 Issue 里，实现它的会话和审计它的会话读不到同一份依据。

## Decision

**四层分工。** 采用 `hewenyu/dsh-osc` 的 `sustainable-engineering` 方法：

- `AGENTS.md`：每次会话都要遵守的规则，每条一到三行。`CLAUDE.md` 只有一行 `@AGENTS.md`。
- `docs/`：当前 commit 已存在的事实，分工见 `docs/AGENTS.md`。
- `.agents/notes/`：决定的原因和被否决的方案。未实现模块的设计放在 `proposed/architecture/`，随实现迁入 `implemented/`。
- `scripts/governance/`：五个零依赖的 Node 脚本，`make lint-docs` 依次运行。

**Skills 入库。** `hewenyu/dsh-osc` 的四个 skill 和 `longbridge/nsh` 的两个 skill 用 `npx skills add --copy` 复制到 `.agents/skills/` 和 `.claude/skills/`，来源和 commit 记在 `skills-lock.json`。`scripts/governance/` 里的脚本从 skill 目录原样复制。

**三条 Ratchet 门禁。** 规则在 `scripts/governance/ratchet.config.json`，基线 `ratchet.baseline.json` 为空，出现一处匹配 `make lint-docs` 就失败：

- `no-sqlite-foreign-keys`：`internal/store/**` 里不出现 `FOREIGN KEY`、`REFERENCES`。
- `no-dataplane-disk-or-db`：`internal/proxy/**`、`internal/router/**` 的非测试文件不导入 `internal/store`、`database/sql`、`modernc.org/sqlite`，不调用 `os.Open`、`os.Create`、`os.WriteFile`、`os.ReadFile`、`os.Mkdir` 等文件函数。
- `no-raw-constant-time-compare`：`internal/config` 之外的非测试代码不调用 `subtle.ConstantTimeCompare`。

**Kiln CI。** `.kiln/workflows/ci.yml` 有 `governance`、`test`、`web`、`build` 四个 job，容器镜像固定 digest。`.kiln/merge.yml` 要求这四个 job 和 `ai-review` 都通过才合并；`.kiln/agent/config.yml` 让 Codex 按 `.kiln/agent/review.md` 审计每个 PR。Go 和 Node 的版本锁在 `.kiln/runtimes.lock`。

## Alternatives considered

- **只在 `AGENTS.md` 写红线，不加 Ratchet 规则。** 落选：散文规则不会让构建失败。外键和数据面 I/O 是加一行就能违反、评审时容易漏看的改动。
- **用 Go 测试或 `golangci-lint` 的 `depguard` 检查导入。** 落选：它们看不到 `internal/store` 里的 `.sql` 文件，也管不了 `os.Open` 这类调用；规则针对的三个目录在采用门禁时还不存在，Go 测试无处安放。正则 Ratchet 对空目录用 `allowEmpty` 先生效，目录出现后自动扫描。
- **Skills 用软链或全局安装。** 落选：CI 的 `governance` job 和别的机器上的会话读不到仓库之外的文件。
- **未实现模块的设计写进 `docs/`。** 落选：`docs/` 会同时出现现状和计划。放在 `proposed/` 里，状态由路径表达，脚本还会检查它有没有 `Alternatives considered` 和 `Acceptance criteria`。
- **用 GitHub Actions。** 落选：合并条件里要有独立 Agent 的审计（`ai-review`）和按最新状态重判的合并队列，这两样由 Kiln 提供，GitHub Actions 没有。

## Consequences

- 违反三条红线中任一条的改动在 `make lint-docs` 和 CI 的 `governance` job 失败。每条规则带 `mustMatch`、`mustNotMatch` 自测，正则写错时脚本以配置错误退出。
- `no-sqlite-foreign-keys`、`no-dataplane-disk-or-db` 带 `allowEmpty: true`：它们的目录里没有文件时不报错，所以目录改名会让规则静默失效。改这三个目录的名字时要同时改 `include`。
- 正则规则有盲区：点导入、别名导入之后的调用、经其他包间接访问磁盘都不会被发现，这部分靠 `.kiln/agent/review.md` 的审计要点。
- 第三方 skill 的文件入库后占 `.agents/skills/` 和 `.claude/skills/` 两份。升级时重新执行 `npx skills add`，并把 `scripts/governance/` 里的脚本一起换掉。
- 每篇文档有字数上限（`scripts/governance/doc-budgets.manifest.json`）。决策记录单篇 1200 字，写不下时拆成两个决定。
