# 架构

RoundJob 是一个**开源分布式轮询调度内核 + 编译期可插拔 Go 框架**：既可以通过 `cmd/scheduler` 开箱即用独立部署，也支持下游通过 Go 模块引用（`pkg/app`、`pkg/plugin`、`pkg/auth`、`pkg/schema`、`pkg/wsagent`）零 Fork 组装为单二进制发行版。

## 分层架构

1. **框架与嵌入入口（`pkg/`）**
   - `pkg/app`：统一装配 PostgreSQL、Redis、CoreServices、AuthProvider、Plugin Registry、Scheduler 与 HTTP API，提供 `app.New` / `app.Run` 与 `WithPlugin` / `WithAuthProvider` / `WithWebFS` / `WithConfig` 选项。
   - `pkg/plugin`：定义正交可组合接口（`Plugin`、`Lifecycle`、`DependencyProvider`、`MigrationProvider`、`RouteProvider`、`ExecutorProvider`、`LogStreamProvider`、`TaskCatalogProvider`、`UIProvider`、`CoreServices`）。
   - `pkg/auth`：可插拔身份认证（`Provider`、`StatelessPrincipalProvider`、`local`、`oidc`）、Cookie + CSRF 双重校验、CORS、分段通配符、`ParamBounds` 交并集及 `Authorizer`。
   - `pkg/schema`：`ParamSchema`（Single Source of Truth JSON Schema 渲染与后端强校验）、防绕过边界守卫、`Sensitive` 参数审计脱敏以及真实生效的 `JobPolicy`（如 `maxConcurrency`）。
   - `pkg/wsagent`：无内部依赖的出向 WebSocket Agent 协议与重连客户端 SDK，供 `cmd/ws-agent` 与下游专用节点复用。

2. **官方内置插件（`plugins/`，基于 `pkg/plugin` Dogfooding）**
   - `plugins/xxl`：兼容 XXL-JOB HTTP 注册/摘除/回调与 `/run`、`/kill`、`/log` 协议（`executor_type="xxl"`）。
   - `plugins/k8s`：Kubernetes `batch/v1` CronJob 控制面（只改对象、不自算 cron）。
   - `plugins/wsagent`：通用多副本 NAT 穿透 Outbound WebSocket Agent 插件（`executor_type="wsagent"`），对外提供 `wsagent.Service` 给兄弟插件复用同一 WS 通道。

3. **可插拔控制台前端（`web/`）**
   - npm workspace 拆分为 `@roundjob/console-shell`（`@roundjob/console-shell` 将 `react`、`react-dom`、`antd` 声明为 `peerDependencies`）与默认开源发行壳 `apps/console`（产物内嵌于 `web/dist`）。

## 无状态多副本存储模型

权威状态全部持久化在 PostgreSQL 与 Redis 中，任意副本水平扩缩容均无需选主：

| 存储 | 内容 |
| --- | --- |
| PostgreSQL（核心表 `001` + 增量表 `002`） | `apps`、`jobs`（含 `executor_type`/`params_schema`/`policy_json`）、`job_logs`、`users`（多 Provider + `is_active` + `PENDING`）、`user_grants`、`audit_logs`、`k8s_clusters` |
| PostgreSQL（插件前缀表 `p_{id}_*`） | 插件独立表，如 `p_wsagent_nodes`、`p_wsagent_log_meta`、`p_wsagent_log_chunks`，在统一 `pg_advisory_lock` 下按 `plugin:{id}:{version}` 幂等迁移 |
| Redis | XXL 实例注册与 TTL、触发锁 `lock:trigger:{jobId}:{fireTimeMs}`、并发锁 `lock:concurrency:{jobId}`、路由游标、OIDC PKCE `state`/`nonce`、WSAgent 节点所有权 `wsagent:node:{nodeId}:owner` 与跨 Pod Pub/Sub 命令/日志流通道 |

## 调度防重与并发守卫

两副本在同一秒同时认为任务到期时，防重依赖两道独立原子检查：

1. `SET lock:trigger:{jobId}:{fireTimeMs} NX EX`（默认 60 秒）：抢锁失败的副本跳过本次触发槽。
2. PostgreSQL `job_logs (job_id, trigger_time_ms)` 唯一索引冲突放弃执行。

当任务配置了 `policyJson.maxConcurrency > 0` 时，调度器会在每任务短 TTL Redis 互斥锁 `lock:concurrency:{jobId}` 保护下原子检查活跃执行数（`handle_code = 0 AND trigger_code IN (0, 200)`）并写入 `job_logs`，再释放互斥锁进入网络派发，消除 TOCTOU 并发超发。错过的秒按 `DO_NOTHING` 处理，所有时间持久化均统一使用 UTC / `TIMESTAMPTZ`。

## 多副本 WSAgent 路由、SSE 与孤儿收割

1. **节点建连与跨 Pod 驱逐**：Agent 通过出向 WS 连接 `/api/plugins/wsagent/public/connect`（Bearer Token 校验），接入 Pod 生成唯一 `connID`，通过 Redis Lua CAS 将 `wsagent:node:{nodeId}:owner` 设为 `{podID}:{connID}`；若该 `nodeId` 先前连在其他 Pod，立即向旧 Pod 发送 `evict` 命令关闭旧连接。
2. **半开连接清理**：服务端与客户端均设置读超时（服务端 `heartbeatTTL`，客户端 `3 * heartbeatInterval`），断联清理仅当 Redis CAS 匹配同一 `podID:connID` 且 PG `WHERE node_id=$1 AND pod_id=$2` 时才标记离线，避免新连接被旧连接误标 `OFFLINE`。
3. **跨 Pod RPC / 派发 / Kill / 日志流**：任意副本收到派发、`LogID` 精确终止、`Beat` 或自定义 `SendRPC` 请求时，通过 Redis Pub/Sub 通道 `wsagent:pod:{podId}:cmd` 转发到实际持有 WS 连接的 Pod 执行，并通过 `wsagent:reply:{reqId}` 回传结果。
4. **实时 SSE 与持久化回放**：`GET /api/logs/{id}/stream` 先订阅 `wsagent:logstream:{logId}` 再从 `p_wsagent_log_chunks` 回放历史分片（按 `seq` 去重），对已处于终态或无分片的历史日志在回放后立即发送 `event: done` 收敛关闭；单次执行日志支持体积上限截断保护与按天保留期清理。
5. **孤儿任务收割**：集群通过 Redis 锁协调定时巡检失联节点下的未完结 `wsagent` 任务；断连超过 `ROUNDJOB_WSAGENT_ORPHAN_GRACE` 后自动标记为失败、释放并发槽位并广播 `OnRunFinished(Orphaned: true)`。

## 指标

每个副本在 `/metrics` 暴露 `roundjob_trigger_total{result}`、`roundjob_trigger_failures_total`、`roundjob_lock_conflicts_total`、`roundjob_registry_instances`、`roundjob_jobs_enabled`、`roundjob_callback_total`、`roundjob_trigger_duration_seconds` 与 `roundjob_scheduler_tick_duration_seconds`。
