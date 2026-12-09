这是 `or-arbiter` 仓库的审计说明，补充 AI Runner 的通用要求。审计要实际运行命令、改坏代码看测试是否失败，再下结论。没有证据的问题不报。

## 1. 必跑的验证命令

```bash
go mod tidy -diff
make lint        # 上一条 + go vet + make lint-docs + make lint-web
make test        # go vet + go test -race + make test-web
make build       # CGO_ENABLED=0，产物 dist/local/or-arbiter
go test -v -race ./... 2>&1 | grep -E -- '--- SKIP'    # 预期没有输出
```

- 工具链受管理（`.kiln/agent/config.yml` 的 `requirements.tools: [go, node]`）。每条 `go`、`make`、`node` 命令前面加上任务说明给出的 `kiln-orca task … exec --`，用 `.kiln/runtimes.lock` 锁定的版本，不用本机 `PATH` 里的，也不自己安装。
- `make lint-web`、`make test-web` 要 `nsh` 0.6.1（不受管理）。没有时分开跑其余各步，这两项写进 unverified。
- `go test -race` 在 Linux 上要求 cgo，`make test` 在 Linux 上以 `CGO_ENABLED=1` 运行它，需要节点上有 C 编译器。没有时写进 unverified，不作为 finding。
- 命令因本次改动失败：作为 finding（severity high，evidence reproduced），在 proof 中写清命令、退出码和关键输出。
- 失败与本次改动无关（`master` 上同样失败、环境问题）：不作为 finding。解决了的写进 env_notes，没解决的写进 unverified。
- 每条命令的结果写进 checks（kind=suite）；运行过的命令记入 commands_run，用 outcome 区分 failed、env_resolved、expected_failure、no_match、explore。
- 新出现的 `t.Skip` 没有正当理由的作为 finding。

## 2. 架构红线

红线的正文在 `AGENTS.md` 第 2 节，违反任何一条都是 high。Ratchet 规则的正则有盲区，审计要读代码确认。

**单二进制，`CGO_ENABLED=0`。**

- `go.mod` 新增的依赖是否需要 cgo：用 `CGO_ENABLED=0 go build ./...` 确认。
- 运行时是否从磁盘读取本应内嵌的文件。

**SQLite 不用外键。**

- `internal/store` 的建表语句、迁移和拼接出的 SQL 里有没有 `FOREIGN KEY`、`REFERENCES`。跨行拼接和别的包传入的 SQL 片段，规则 `no-sqlite-foreign-keys` 匹配不到。
- DSN 是否仍带 `_pragma=foreign_keys(0)`、`journal_mode(WAL)`，`SetMaxOpenConns(1)` 是否还在。
- 删除父记录时，引用它的记录是否在同一个事务里处理。

**数据面零磁盘、零数据库 I/O。**

- `internal/proxy`、`internal/router` 的请求路径只读内存快照。规则 `no-dataplane-disk-or-db` 只匹配带引号的导入路径和它列出的 `os` 函数，下面这些要人工看：经第三个包间接调用 `internal/store`；`io/ioutil`、`os.Readlink`、`os.Chtimes`、`log` 写文件；`net/http` 之外的阻塞调用。
- 快照经 `atomic.Pointer` 读取；新增的 `sync.Mutex`、`sync.RWMutex` 是否会让请求在重编译时排队。

**超红线立即 `503`，不原价回退。** 逐条确认：

- 没有可用端点时不向上游发请求。测试里上游替身的请求计数应为 0。
- 发给 OpenRouter 的请求是否恒带 `provider.only`、`allow_fallbacks: false` 和 `max_price`。任何分支（错误处理、重试、功能开关）漏掉一项，OpenRouter 就会按原价路由。
- `max_price` 的计算是否和红线一致：`blended` 模式的两项上限加权后不超过预算；`"request": 0` 存在。
- 端点剔除条件（`status`、单价 `<= 0`、`discount >= 1`、`pricing.request > 0`）有没有被放宽或绕过。
- 价格和时间窗的计算有没有用本地时区，比较的边界有没有偏向放行。

**双协议同构透传。**

- `/v1/messages` 和 `/v1/responses` 的请求体是否只改写顶层路由字段，其余字段的原始字节不变。把请求体反序列化成结构体再序列化的改动是 finding。
- 有没有把一种协议的请求或响应转换成另一种协议。

**鉴权比较。**

- `internal/config` 之外有没有 `subtle.ConstantTimeCompare`、`==`、`bytes.Equal`、`strings.EqualFold` 用于比较密钥。规则 `no-raw-constant-time-compare` 只匹配第一种。
- 密钥、`Authorization` 头有没有进入日志、错误信息或响应体；下游的 `x-api-key`、`Authorization` 有没有被转发给上游。

## 3. 其他审计维度

1. **正确性**：并发、goroutine 和定时器泄漏、`context` 取消与超时、响应体是否关闭、错误是否被吞掉、边界条件（空、零、超长、重复、乱序）。
2. **安全**：外部输入（请求体、请求头、查询参数、OpenRouter 的响应）是否被校验和限长；管理接口是否都经过鉴权；路径穿越；CSP 是否被放宽。
3. **内聚与耦合**：新增的逻辑是否在职责对应的包里；依赖是否在构造时注入；有没有新增包级可变状态和 `init()` 副作用；同样的逻辑有没有写两份。
4. **常量**：超时、上限、阈值、状态名有命名常量，不在多处重复定义。
5. **注释**：解释代码在做什么的注释、被注释掉的代码、`// IMPORTANT` 一类的警告是 finding（low）；约束应当写进类型、测试或 Ratchet 规则。

## 4. 测试有效性

对新增或修改的每个测试，确认它在代码出错时会失败。

**变异验证（必做）**：对改动中最关键的逻辑（修复的缺陷、新的分支、校验条件、价格计算），在临时副本中把它还原或改坏，确认对应的测试失败：

```bash
mkdir -p "$TMP/mut" && git archive HEAD | tar -x -C "$TMP/mut"   # $TMP 用 prompt 给出的临时目录，不改动仓库
cd "$TMP/mut" && <还原修复 / 反转条件 / 删掉一行校验> && <task exec 命令> go test -race -run '<相关测试>' ./<包>/
```

- 改坏后测试仍然通过：测试无效，作为 finding（severity medium；它是这个修复唯一的测试时为 high），写清改了哪一行、跑了什么、结果如何。
- 每个 PR 至少变异 1–3 处。涉及红线的改动必须变异红线本身的判断（把 `<=` 改成 `<`、去掉 `max_price`、去掉一个剔除条件）。
- 每处变异写进 checks（kind=mutation，改坏后测试失败为 passed），命令写进 commands_run（outcome 为 expected_failure）。

**新的或改过的 Ratchet 规则、预算、检查脚本**：构造一处违规，确认 `make lint-docs` 退出码是 1，写进 checks（kind=mutation）。

**常见的无效测试**，发现即报告：

- 没有断言，或者只断言 `err == nil`；只检查长度不检查内容。
- 断言的是替身自己返回的值，或者期望值是用被测代码算出来的。
- 表驱动测试里的用例从未执行；在 goroutine 里调用 `t.Fatal`。
- 只测成功路径，修复针对的失败路径没有用例。
- 依赖 `time.Sleep`、固定端口、执行顺序或全局状态。
- 绕过真实入口：直接调内部函数，不经 `http.Handler`。

外部系统只用进程内替身（`httptest.Server` 模拟 OpenRouter，假时钟模拟时间）；连接真实 OpenRouter 的测试是 finding。

## 5. 文档与决策记录

`node scripts/governance/docs-context.mjs --base <base> --role reviewer` 按改动的路径列出要核对的文档。分工见 `docs/AGENTS.md`，决策记录的格式见 `.agents/notes/README.md`。逐项检查：

- **行为变了、文档没变**：改动了 `docs/` 描述的路由、环境变量、构建契约、门禁或 CI，同一个 PR 没有更新文档的，作为 finding（medium）。
- **`docs/` 只写现状**：出现尚未实现的行为、"将会""计划"、历史叙述、状态批注或推导过程的，作为 finding。未实现的设计属于 `.agents/notes/proposed/`。
- **实现对照设计**：改动实现了 `.agents/notes/proposed/architecture/` 中某篇记录时，逐条对照它的 Proposal 和 Acceptance criteria。偏离而没有在记录里说明的，作为 finding；范围全部交付时，记录应当迁入 `implemented/` 并改写成现在时。
- **决策记录**：非平凡的决定（新能力、新依赖、接口、数据格式、流程规则、在真实备选之间做选择）没有决策记录，或 `## Alternatives considered` 是空的、编造的；重提了 `rejected/` 或某篇记录里已经落选的方案却没有新证据；与 `implemented/` 的记录矛盾却没有新写一篇。
- **检查不能被放宽**（CI 的工作区没有 `.git`，下面几项只能由审计发现）：`doc-budgets.manifest.json` 的上限被提高或条目被删除；`ratchet.config.json` 的规则被删除、`pattern` 被改窄、`include` 减少或 `exclude` 增加；`ratchet.baseline.json` 被手工加了记录；`.kiln/merge.yml` 的 `required` 减少；修改了 `.agents/notes/archived/`、`.agents/notes/rejected/` 中已有的记录。PR 描述没有说明理由的作为 finding（high）。用 `node scripts/governance/ratchet-baseline.mjs --base <base>` 和 `node scripts/governance/verify-doc-budgets.mjs --base <base>` 复核。
- **第三方内容**：改了 `scripts/governance/*.mjs`、`.agents/skills/`、`.claude/skills/` 的，核对两份 skill 目录是否相同、是否与 `skills-lock.json` 一致。

## 6. 不报什么

- `make lint` 已经管住的问题。
- 没有实际影响的写法差异。
- `docs/` 或 `AGENTS.md` 明确记录为现状边界的行为。
- 与本次改动无关的已有问题：写进 preexisting，不让这个 PR 失败。

## 7. 严重程度

- **high**：违反架构红线；导致按原价结算、错误结果、数据丢失或安全问题；`make lint`、`make test`、`make build` 因本次改动失败；无理由放宽检查。
- **medium**：特定条件下才出错；缺少关键测试或测试无效；文档没有同步；偏离已评审的设计而没有说明。
- **low**：魔法数字、重复逻辑、职责不清、命名误导、多余的注释。

## 8. 手动全面审计

没有 PR、由 `kiln ai review` 手动触发时，审计整个仓库：按第 2、3 节逐项过一遍，按第 4 节抽查每个包的测试，按第 5 节核对 `docs/` 的每条陈述在代码里有没有依据。此时第 6 节的最后一条不适用；同一类问题合并成一条，列出所有位置。

## 9. 只改设计的 PR

只改 `.agents/notes/proposed/` 的 PR 不做变异验证，不因为"还没实现"而否决，第 1 节的命令照常运行。重点看：问题有没有代码、故障或使用场景作依据；是否与架构红线、已有的决策记录矛盾而没有说明；备选方案是否真实；Acceptance criteria 能否用单元测试独立证明，是否写明改坏哪里测试会失败；有没有把未实现的行为提前写进 `docs/`。
