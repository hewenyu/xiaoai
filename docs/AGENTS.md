# 文档规范

本文件规定事实放在哪里、文档怎么写，用于 `docs/`、`README.md` 和根 `AGENTS.md`。[决策记录](../.agents/notes/README.md)有自己的格式。

## 一个事实只有一个归属

| 位置 | 放什么 | 不放什么 |
|---|---|---|
| 根 [AGENTS.md](../AGENTS.md) | 每次会话都要遵守的规则，每条一到三行并链接归属 | 示例、步骤、从别处抄来的细节 |
| [architecture.md](architecture.md) | 当前 commit 已存在的模块、HTTP 路由、构建契约、环境变量、治理门禁、CI | 尚未实现的模块、决策理由 |
| [pricing-and-routing.md](pricing-and-routing.md)、[proxy-and-admin.md](proxy-and-admin.md)、[admin-console.md](admin-console.md) | 定价与选路、代理与管理 API、管理台的契约；设计标准在 `web/DESIGN.md` | 理由 |
| [README.md](../README.md) | 构建、运行和开发命令 | 设计 |
| [.kiln/agent/review.md](../.kiln/agent/review.md) | 审计标准 | 项目通用约定（在根 `AGENTS.md`） |
| [.agents/notes/](../.agents/notes/README.md) | 决定的原因、被否决的方案、未实现模块的设计（`proposed/`） | 现状说明 |

## 写法

- **只写现状。** `docs/` 的每句话都能在当前 commit 的代码或配置里找到依据。不写"将会""计划""即将"，不写"原来""现在改为"，不写"已实现"之类的状态批注。
- **未实现的设计不进 `docs/`。** 它们在 `.agents/notes/proposed/`。实现合入的那个改动把行为写进 `docs/`，并把记录迁入 `implemented/`。
- **链接，不重述。** 加规则之前先搜一个有辨识度的短语，已有就链接。
- **不手抄源码拥有的清单**（常量的值、配置项全集）。写语义，清单链接到源文件。
- **不写推导过程。** 只留结论性的契约。
- **写准确的名字。** 函数、文件、字段、命令、状态码，不用比喻。
- **一篇文档一种用途。** 参考（架构、契约）、操作步骤、解释（决策记录）分开写并互相链接。

## 字数预算

上限在 `scripts/governance/doc-budgets.manifest.json`，`make lint-docs` 检查。超出时依次：把内容搬到归属并留一行链接；按契约拆分；精简；最后才在 PR 中说明理由提高上限。

## 归属配置

`scripts/governance/docs-ownership.manifest.json` 记录"改哪些路径要核对哪些文档"。新增顶层目录或 `docs/` 文档时，在同一个改动里更新它。`node scripts/governance/docs-context.mjs --check` 检查它引用的文件存在、每个归属至少匹配一个文件。
