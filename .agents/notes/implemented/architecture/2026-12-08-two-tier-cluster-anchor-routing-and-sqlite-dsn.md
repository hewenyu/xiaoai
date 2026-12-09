# Agent Note: 单连接 WAL SQLite、无锁快照和 5% 锚点分簇排序，不用两两 5% 比较函数

Status: implemented

## Problem

每个请求都要选路，配置和端点价格在后台变化。有四个问题：

- 数据面每个请求查一次 SQLite，会把磁盘延迟和 `SQLITE_BUSY` 带进转发路径；多个连接并发写会互相锁住。
- 价格窗口和规则窗口在固定时刻开关，路由表要在边界前后重算。重算定时器的延迟算成零或负数时，定时器反复立即触发。
- 价格差在 5% 以内的端点，应当优先选量化精度高、Tier 高的。"差 5% 以内视为相等"不是传递关系。
- 同一会话的请求换端点会丢掉上游的 KV Cache。

## Decision

行为契约在 [docs/pricing-and-routing.md](../../../../docs/pricing-and-routing.md)。

**存储（`internal/store`）。** 驱动是 `modernc.org/sqlite`，DSN 的参数固定为：

```
_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(0)
```

`db.SetMaxOpenConns(1)`，全部读写在一个连接上串行。表不声明外键。`internal/store` 导入 `internal/router` 的配置类型并实现 `router.ConfigSource`，校验规则只写在 `router` 的 `Validate` 方法里；`internal/router` 不导入 `internal/store`。

**快照（`internal/router`）。** 路由表是不可变的 `Snapshot`，经 `atomic.Pointer` 发布。`Refresh` 读配置、拉取 `/endpoints`、编译新快照并整体替换；数据面的 `SelectCandidates` 只 `Load()`，不加锁。一个模型拉取失败时沿用它上一轮的端点，其他模型照常更新。

**边界唤醒。** 价格 override 和规则时间窗的每个边界 $T_b$ 产生两个候选唤醒点 $\{T_b - G, T_b\}$，$G$ 是路由组 `schedule_json` 的 `grace_buffer_sec`，默认 15 秒。定时器取候选里严格满足 `After(now)` 的最早一个，等于或早于 `now` 的丢弃。唤醒时用缓存的配置和端点重编译，不访问数据库和 OpenRouter。

**排序。** 候选端点先按测速是否完整分成前后两层，再做请求级过滤（冷却池、容量、参数和工具量化精度、阶梯价后的红线），最后在每层内做锚点分簇（Cluster-Anchor Bucketing）：按 4:1 加权含费成本升序，第一个端点作锚点，成本不超过锚点 1.05 倍的归入同一簇，第一个超出的成为下一簇的锚点。簇内按量化精度、Tier 从高到低，再按固定的键打破平局。过滤在分簇之前，被过滤掉的端点不当锚点。

**会话粘性。** Sticky 缓存的键是 `(路由组, session_id)`，一个组的会话不会命中另一个组的记录。超过 256 字节或含控制字符的 `session_id` 换成它的 SHA-256 摘要。缓存有容量上限和 TTL。

## Alternatives considered

- **用"价格差 5% 以内视为相等"的两两比较函数排序。** 落选：价格 100、104、108 的三个端点，前两个相等，后两个相等，第一和第三不相等，不满足 `sort` 要求的严格弱序。结果随输入顺序变化。锚点分簇只把每个端点和所在簇的锚点比，划分是确定的。
- **先分簇再做请求级过滤。** 落选：锚点可能随后被过滤掉，剩下的端点是按一个已经不在候选里的价格分的簇。
- **多个连接的连接池。** 落选：读事务升级成写事务时 `busy_timeout` 不生效，直接返回 `SQLITE_BUSY`。
- **数据面按请求查 SQLite，或用 `sync.RWMutex` 保护可变的路由表。** 落选：前者让转发路径多一次磁盘读，后者让请求在重编译期间排队。
- **边界唤醒只用 $T_b$，并接受不早于 `now` 的候选。** 落选：没有 $T_b - G$ 时，提前关窗的价格晚 $G$ 才进快照；候选等于 `now` 时延迟为零，定时器触发后算出同一个候选，进入死循环。
- **边界唤醒时重新拉取 `/endpoints`。** 落选：边界时刻从已缓存的 `overrides` 就能算出，重新拉取让关窗时刻取决于一次网络请求的耗时。
- **`internal/store` 定义自己的路由组类型，再转换成 `router.GroupConfig`。** 落选：字段和校验规则写两份，只改一处时，存得进的配置在快照里不合法。

## Consequences

- 16 个 goroutine 并发读写 `internal/store` 没有 `SQLITE_BUSY`；去掉 `SetMaxOpenConns(1)` 后同一个测试出现 `SQLITE_BUSY`。
- 假时钟下重编译的时刻正好是全部唤醒点；把 `After(now)` 改成 `!Before(now)`，边界单测失败。
- 单连接把管理面的读写也串行化，慢查询会挡住保存配置。
- 簇内最贵的端点可能因为精度高排在最前，多付最多 5%。
- 一个模型持续拉取失败时，快照一直用它上一轮的端点。
- `router.GroupConfig` 的字段改名会改变 `models_json`、`filters_json`、`schedule_json` 的格式。
