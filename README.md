# RoundJob

RoundJob 是一个用 Go 编写的**开源分布式轮询调度内核 + 编译期可插拔框架**（`v0.2.0`）。核心保持无状态多副本水平扩展，权威数据持久化在 PostgreSQL 与 Redis。官方标准发行版（`cmd/scheduler`）内置兼容 XXL-JOB 协议的 `xxl` 执行器插件、`wsagent` 跨网段出向 WebSocket Agent 插件以及独立的 Kubernetes `k8s` CronJob 管理面；同时通过 `pkg/app`、`pkg/plugin`、`pkg/auth`、`pkg/schema`、`pkg/wsagent` 暴露稳定 Go SDK，允许下游团队零 Fork 编译组装为单一可执行文件。

协议按公开 HTTP 契约实现。本仓库不包含 xxl-job-core，也没有从 xxl-job-admin 或其它 GPL 调度器派生源码。许可证是 Apache-2.0。

## 能力

- **开源可插拔 Go 框架**：提供 `pkg/app`（`app.New` / `WithPlugin` / `WithAuthProvider` / `WithWebFS`）、正交可组合接口 `pkg/plugin`（支持 `DependencyProvider` 拓扑启停与 sibling `Service` 共享）、可插拔认证 `pkg/auth`（内置 `local` 与通用 `oidc`，支持 Cookie + CSRF + CORS 防护）；零 Fork 示例见 [examples/custom-distro](examples/custom-distro/main.go)
- **标准分布式轮询调度**：支持执行器注册、TTL 过期、回调、手动触发、重跑/终止与调度日志；支持 `APP_ROUND`（同 App 共用轮询游标）、`JOB_ROUND`（兼容 `ROUND`）、`RANDOM`、`FAILOVER` 路由
- **集群防重与并发控制**：Redis `SET NX` 槽锁 + PostgreSQL `job_logs (job_id, trigger_time_ms)` 唯一索引双层防重，无选主单点；支持 `policyJson.maxConcurrency` 在 Redis 互斥锁保护下的并发派发控制
- **多副本 NAT 穿透 Outbound WebSocket Agent（`plugins/wsagent` + `pkg/wsagent` + `cmd/ws-agent`）**：内网/边缘节点出向建连，基于 Redis 节点所有权 CAS + Pub/Sub 实现跨 Pod 派发、`LogID` 精确 Kill、自定义 RPC（`SendRPC`）、实时 SSE 日志流、单次体积上限与保留期清理，以及失联节点孤儿任务自动收割
- **细粒度动态授权、参数 Schema 与操作审计**：基于 `pkg/schema` 实现任务参数 JSON Schema 前端渲染 + 后端强校验与 `ParamBounds` 边界防绕过守卫（支持白名单/数值/时间窗口约束）；`user_grants` 支持多 Provider 作用域隔离，所有关键变更与执行写入 `audit_logs`
- **Kubernetes CronJob 管理面（`plugins/k8s`）**：独立菜单与 API（`/k8s/*`），只负责查看、暂停、恢复、改 spec 与按模板触发创建 Job，不自算 cron
- **可插拔 React 控制台（`web/`）**：`web/packages/console-shell`（`@roundjob/console-shell`）与 `web/apps/console` 默认构建产物通过 `embed.FS` 内嵌单二进制，可经 `/api/plugins/manifest` 动态呈现插件菜单、Schema 表单与能力开关
- **可观测与交付**：OpenAPI（`/openapi.json`、`/openapi.yaml`）、Prometheus 指标（`/metrics`）、JSON 日志、`docker compose` 双副本部署与 Helm Chart

不做工作流 / DAG、多租户计费，也不把 CronJob 和执行器任务合成一种调度。

## 快速开始

```bash
docker compose -f deploy/docker-compose.yml up --build
```

- 控制台副本 1：<http://127.0.0.1:8080/>
- 控制台副本 2：<http://127.0.0.1:8081/>
- 开发账号：`admin` / `admin`
- 执行器令牌：`roundjob-dev-token`（compose 显式写入，生产二进制不会带一个默认开启的空令牌）

健康检查：`GET /healthz` 只表示进程活着，`GET /readyz` 会探测 PostgreSQL 和 Redis。镜像里的探针是 `roundjob healthcheck`。

带两个示例执行器：

```bash
docker compose -f deploy/docker-compose.yml --profile demo up --build
```

或在宿主机：

```bash
export STUB_ADMIN=http://127.0.0.1:8080/xxl-job-admin
export STUB_APP=sample-executor
export STUB_TOKEN=roundjob-dev-token
STUB_LISTEN=:9999 STUB_ADVERTISE=http://127.0.0.1:9999/ go run ./cmd/stub-executor
STUB_LISTEN=:9998 STUB_ADVERTISE=http://127.0.0.1:9998/ go run ./cmd/stub-executor
```

先在控制台新建 AppName `sample-executor`（自动注册）。大约 20 秒内「在线机器」会出现地址；停掉进程并等待 `ROUNDJOB_REGISTRY_TTL`（默认 90 秒）后地址消失。`scripts/demo.sh` 会登录并创建一条每 10 秒触发、路由为 `APP_ROUND` 的任务。

官方 sample executor 同样可用，把下面三项对齐即可：

```properties
xxl.job.admin.addresses=http://127.0.0.1:8080/xxl-job-admin
xxl.job.accessToken=roundjob-dev-token
xxl.job.executor.appname=sample-executor
```

## 架构、插件与协议

- [架构](docs/architecture.md)：分层架构、无状态多副本存储模型、并发守卫与 WSAgent 跨 Pod 路由
- [插件与自定义发行版指南](docs/plugins.md)：`pkg/plugin`、`pkg/auth`、`@roundjob/console-shell` 与 `WithWebFS` 单二进制组装
- [自定义发行版示例](examples/custom-distro/main.go)：零 Fork 引入 RoundJob 并组装自定义 Go 插件 + AuthProvider + React 页面
- [协议](docs/protocol.md)：路径、`logDateTim` / `logDateTime`、`/run` 与 `/trigger`
- [配置](docs/config.md)：全部 `ROUNDJOB_*` 环境变量

核心 Redis 键：

- `registry:{appName}` 与 `registry:inst:{app}:{addr}`（带 TTL）
- `lock:trigger:{jobId}:{fireTimeMs}`、`lock:concurrency:{jobId}`
- `route:app:{appName}:rr`、`route:job:{jobId}:rr`
- `wsagent:node:{nodeId}:owner`、`wsagent:pod:{podId}:cmd`、`wsagent:logstream:{logId}`

Cron 是带秒的 Quartz 表达式，星期 `1=周日`。限制星期时日字段写 `?`。Kubernetes CronJob 的 schedule 是 5 段，两边的解析器不共用。

`FAILOVER` 按地址排序做 `/beat`。`BUSYOVER` 未实现；`idleBeat` 只针对单个 jobId，不要把它理解成跨任务负载均衡。

## 测试

```bash
go test ./...
```

与完成标准对应的用例：

| 用例 | 证明 |
| --- | --- |
| `TestTwoReplicasNoDoubleFire` | 两个调度器、同一触发秒、多任务，执行器只被调用一次；锁冲突计数增加 |
| `TestUniqueIndexAbortsSecondFire` | 锁被绕过时，唯一索引仍挡住第二次执行 |
| `TestAppRoundSpreadsBetterThanPerJobCursor` | 32 个任务的第一次触发，`APP_ROUND` 均匀落到 4 台；各任务独立游标从 0 开始时全部落到第一台 |
| `TestAppRoundOnOneTickIsEven` | 同一次 tick 上的 `APP_ROUND` 均匀分布 |
| `TestRegistryExpiresAndIsNotListed` | TTL 过后不再可路由 |
| `TestConsoleProtocolCallbackAndMenus` | 注册、触发、回调、控制台菜单文案、CronJob fake client、拒绝把 token 写入数据库 |

PostgreSQL 仓库测试在设置 `ROUNDJOB_TEST_DATABASE_URL` 后运行，默认 `go test ./...` 会跳过它。

## Helm

```bash
helm template roundjob deploy/helm/roundjob \
  --set secret.databaseUrl='postgres://user:pass@pg:5432/roundjob?sslmode=disable' \
  --set secret.accessToken='replace-me' \
  --set secret.sessionSecret='replace-me-16chars' \
  --set secret.adminPassword='replace-me' \
  --set config.redisAddr=redis:6379
```

`replicaCount` 默认 2。生产环境若 access token 为空且没有显式打开 `allowEmptyAccessToken`，进程会拒绝启动。Kubeconfig 通过文件或集群内 ServiceAccount 提供，不进数据库。

## 本地开发

需要 Go 1.22+。

```bash
export ROUNDJOB_DATABASE_URL='postgres://roundjob:roundjob@127.0.0.1:5432/roundjob?sslmode=disable'
export ROUNDJOB_REDIS_ADDR=127.0.0.1:6379
export ROUNDJOB_ACCESS_TOKEN=roundjob-dev-token
export ROUNDJOB_SESSION_SECRET=roundjob-dev-session-secret
export ROUNDJOB_ADMIN_PASSWORD=admin
go run ./cmd/scheduler
```

模式表位于 `internal/store/pg/sql/001_init.sql` 与增量迁移 `002_authz_schema_audit.sql`（启动时在 `pg_advisory_lock` 下幂等执行，并与 `migrations/` 保持同步）。插件迁移以 `plugin:{id}:{version}` 独立记录。

## English

RoundJob (`v0.2.0`) is an open-source stateless distributed polling scheduler and compile-time pluggable Go framework. PostgreSQL holds apps, jobs (`executor_type`, `params_schema`, `policy_json`), dispatch logs, multi-provider users, fine-grained `user_grants` (with `ParamBounds`), `audit_logs`, Kubernetes connection references, and plugin-prefixed tables (`p_{id}_*`). Redis holds the XXL executor registry with TTL, trigger slot and concurrency locks, round-robin cursors, and multi-replica Outbound WebSocket Agent (`wsagent`) ownership + Pub/Sub RPC/SSE log-stream channels. Every replica runs the HTTP/SSE API, plugin endpoints, scheduler tick, and CronJob control plane without leader election.

Downstream teams can assemble zero-fork single binaries by importing `pkg/app`, `pkg/plugin`, `pkg/auth`, `pkg/schema`, and `pkg/wsagent`, optionally plugging in custom Go executors, OIDC/SSO authenticators, and React extension pages wrapped with `@roundjob/console-shell` via `app.WithWebFS(...)` (see [docs/plugins.md](docs/plugins.md) and [examples/custom-distro](examples/custom-distro/main.go)).

`APP_ROUND` increments `route:app:{appName}:rr`, so jobs that share an AppName spread across sorted live addresses. `JOB_ROUND` keeps a per-job cursor. `FAILOVER` heartbeats with `/beat` in address order. `BUSYOVER` is not implemented. Expired registry keys are not routed to.

The default XXL executor trigger path is `/run`. Verify `/run` versus `/trigger` for the xxl-job-core version you run, and set `ROUNDJOB_EXECUTOR_TRIGGER_PATH` if needed. Callbacks and log fetches use the historical field `logDateTim`. Trigger bodies use `logDateTime`.

Production refuses to start with an empty access token unless `ROUNDJOB_ALLOW_EMPTY_ACCESS_TOKEN=true`. Secrets never go into Postgres: kubeconfig is a file path or the in-cluster service account.

```bash
docker compose -f deploy/docker-compose.yml up --build
go test -race ./...
```

Console: <http://127.0.0.1:8080/> and the second replica on port 8081. Dev login `admin` / `admin`. Token in compose: `roundjob-dev-token`. OpenAPI: `/openapi.json`. Metrics: `/metrics`. Plugin manifest: `/api/plugins/manifest`.

## License

Apache License 2.0. See [LICENSE](LICENSE).
