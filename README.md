# or-arbiter

OpenRouter 二级智能算力套利网关。Go 模块 `github.com/hewenyu/xiaoai`，产物是单个二进制 `or-arbiter`。

二进制提供 Anthropic `/v1/messages` 和 OpenAI `/v1/responses` 两个代理入口、管理 API 和内嵌的管理台。路由和环境变量见 [docs/architecture.md](docs/architecture.md)，代理与管理 API 的契约见 [docs/proxy-and-admin.md](docs/proxy-and-admin.md)，管理台前端见 [docs/admin-console.md](docs/admin-console.md)。

## 构建与运行

需要 Go 1.27.3；文档检查需要 Node 18 或更高版本；打包和测试管理台需要 [nsh](https://nsh.dev/docs/installation.md) 0.6.1。

```sh
make web build    # 只 make build 也能构建，/admin/ 是占位页
INTERNAL_API_KEY=<下游密钥> ADMIN_PASSWORD=<管理密码> LISTEN_ADDR=127.0.0.1:8090 dist/local/or-arbiter
curl http://127.0.0.1:8090/healthz    # {"status":"ok"}
```

`INTERNAL_API_KEY` 和 `ADMIN_PASSWORD` 必填。`LISTEN_ADDR` 不设置时监听 `:8090`，`DB_PATH` 不设置时数据库是 `./arbiter.db`。

首次启动后写入 OpenRouter 密钥并创建路由组，代理入口才有可用的模型：

```sh
curl -X PUT http://127.0.0.1:8090/admin/api/settings \
  -H "Authorization: Bearer <管理密码>" -d '{"openrouter_api_key":"<OpenRouter 密钥>"}'
curl -X POST http://127.0.0.1:8090/admin/api/groups \
  -H "Authorization: Bearer <管理密码>" \
  -d '{"alias":"sonnet-cheap","baseline_prompt_1m":3,"baseline_completion_1m":15,"models":[{"model_id":"<author>/<slug>","tier":1}]}'
curl http://127.0.0.1:8090/v1/models -H "Authorization: Bearer <下游密钥>"
```

管理台在 `http://127.0.0.1:8090/admin/`，用 `ADMIN_PASSWORD` 登录。上面两步也可以在它的"全局设置"和"路由组规则"页里做。

改前端时不必每次重新打包：`cd web && nsh run --target web` 启动带热更新的开发页面，它默认请求 `http://127.0.0.1:8090/admin/api`，锁屏上的"管理 API 地址"可以改。

## 开发

```sh
make test        # go vet + go test -race + make test-web
make lint        # make lint-docs + go mod tidy -diff + go vet + make lint-web
make lint-docs   # 字数预算、决策记录格式、链接、文档归属、Ratchet 门禁
make test-web    # cd web && nsh test
make lint-web    # cd web && nsh check
make clean       # 删除 dist/、internal/webui/dist/admin/、web/.nsh/out/
```

- 项目规则和架构红线：[AGENTS.md](AGENTS.md)
- 文档分工：[docs/AGENTS.md](docs/AGENTS.md)
- 决策记录：[.agents/notes/](.agents/notes/README.md)
- 审计标准：[.kiln/agent/review.md](.kiln/agent/review.md)

CI 配置在 `.kiln/`，由自托管的 Kiln 执行。
