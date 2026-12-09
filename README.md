# or-arbiter

OpenRouter 二级智能算力套利网关。Go 模块 `github.com/hewenyu/xiaoai`，产物是单个二进制 `or-arbiter`。

这个 commit 里的二进制提供健康检查和内嵌的管理台占位页，路由和环境变量见 [docs/architecture.md](docs/architecture.md)。

## 构建与运行

需要 Go 1.27.3；文档检查需要 Node 18 或更高版本。

```sh
make build
LISTEN_ADDR=127.0.0.1:8090 dist/local/or-arbiter
curl http://127.0.0.1:8090/healthz    # {"status":"ok"}
```

`LISTEN_ADDR` 不设置时监听 `:8090`。管理台在 `http://127.0.0.1:8090/admin/`。

## 开发

```sh
make test        # go vet + go test -race
make lint        # go mod tidy -diff + go vet + make lint-docs
make lint-docs   # 字数预算、决策记录格式、链接、文档归属、Ratchet 门禁
make clean       # 删除 dist/
```

- 项目规则和架构红线：[AGENTS.md](AGENTS.md)
- 文档分工：[docs/AGENTS.md](docs/AGENTS.md)
- 决策记录：[.agents/notes/](.agents/notes/README.md)
- 审计标准：[.kiln/agent/review.md](.kiln/agent/review.md)

CI 配置在 `.kiln/`，由自托管的 Kiln 执行。
