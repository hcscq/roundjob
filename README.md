# RoundJob

RoundJob 是一个用 Go 编写的调度控制台，兼容 XXL-JOB 执行器的 HTTP 协议。每个副本无状态，权威数据在 PostgreSQL 和 Redis。同一执行器（AppName）下的任务可以用 `APP_ROUND` 共用一个轮询游标。Kubernetes CronJob 是另一套管理面，只负责查看、暂停、恢复、改 spec，以及按模板创建一个 Job。

协议按公开 HTTP 契约实现。本仓库不包含 xxl-job-core，也没有从 xxl-job-admin 或其它 GPL 调度器派生源码。许可证是 Apache-2.0。

## 能力

- 执行器注册、TTL 过期、回调、手动触发、启停、调度日志
- 路由：`APP_ROUND`、`JOB_ROUND`（兼容名称 `ROUND`）、`RANDOM`、`FAILOVER`、`BUSYOVER`
- 集群防重：Redis `SET NX` 锁，加上 `(job_id, trigger_time)` 唯一索引。不依赖选主
- 控制台两个顶级菜单：「执行器任务」和「集群 CronJob」
- OpenAPI：`/openapi.json`、`/openapi.yaml`
- Prometheus 指标与 JSON 日志
- `docker compose` 启动 PostgreSQL、Redis 和两个调度副本
- Helm 多副本，配置走环境变量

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

## 架构与协议

- [架构](docs/architecture.md)：状态放在哪里、两道防重、路由键、指标
- [协议](docs/protocol.md)：路径、`logDateTim` / `logDateTime`、`/run` 与 `/trigger`
- [配置](docs/config.md)：全部 `ROUNDJOB_*` 环境变量

Redis 键：

- `registry:{appName}` 与 `registry:inst:{app}:{addr}`（带 TTL）
- `lock:trigger:{jobId}:{fireTimeMs}`
- `route:app:{appName}:rr`、`route:job:{jobId}:rr`

Cron 是带秒的 Quartz 表达式，星期 `1=周日`。限制星期时日字段写 `?`。Kubernetes CronJob 的 schedule 是 5 段或标准宏，时区在 `spec.timeZone`。执行器任务的下次触发预览是 `/api/cron/next`，CronJob 编辑预览是 `/k8s/cron/next`，两边的解析器不共用。

`FAILOVER` 按地址排序做 `/beat`。`BUSYOVER` 按同一顺序对当前任务做 `/idleBeat`，选第一台返回成功的空闲实例；全部忙或探测失败则这次触发失败，不会退回一台正忙的机器。`idleBeat` 只针对单个 jobId，不要把它理解成跨任务负载均衡。控制台路由下拉或 `"routeStrategy": "BUSYOVER"` 都可以选。行为、失败时的指标和还没覆盖的空隙见 [架构](docs/architecture.md)。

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
| `TestBusyoverSkipsBusyAndDown` | `BUSYOVER` 按地址排序跳过忙和失联实例，选中第一台空闲实例，且不调用 `/beat` |
| `TestBusyoverAllBusyDoesNotRun` | 全部忙时触发失败，不调用执行器 |
| `TestAPIBusyoverPrefersIdleExecutor` | 控制台 API 接受 `busyover`，自动注册的两台 stub 里只触发空闲的那台 |

PostgreSQL 仓库测试在设置 `ROUNDJOB_TEST_DATABASE_URL` 后运行，默认 `go test ./...` 会跳过它。

Kubernetes CronJob 验收不在 `go test ./...` 里。它会起一个本机 kind 集群，用 chart 同一组 RBAC，通过 HTTP 做 list、get、修改、暂停、恢复和按模板触发，并核对 API server 上的对象。不创建、不删除 CronJob 对象。

```bash
bash scripts/k8s-cronjob-it.sh
```

说明见 [docs/k8s-cronjob-it.md](docs/k8s-cronjob-it.md)。

官方 xxl-job-core 3.5.0 联测不在 `go test ./...` 里，需要 Docker。它会拉起 dev compose、一个只依赖 `xxl-job-core` 的执行器，然后跑注册、触发、回调、`idleBeat`、终止、拉日志和 `registryRemove`。stub 的 `--profile demo` 不受影响。

```bash
bash scripts/xxl-core-it.sh
```

说明和 3.5.0 与 2.x 的差异见 [docs/xxl-core-it.md](docs/xxl-core-it.md)。3.5.0 的触发路径是 `/trigger`，回调体是 `callbackList`，执行器要求 `XXL-JOB-APPNAME`。

## Helm

```bash
helm template roundjob deploy/helm/roundjob \
  --set secret.databaseUrl='postgres://user:pass@pg:5432/roundjob?sslmode=disable' \
  --set secret.accessToken='replace-me' \
  --set secret.sessionSecret='replace-me-16chars' \
  --set secret.adminPassword='replace-me' \
  --set config.redisAddr=redis:6379
```

`replicaCount` 默认 2。生产环境若 access token 为空且没有显式打开 `allowEmptyAccessToken`，进程会拒绝启动。Kubeconfig 通过文件或集群内 ServiceAccount 提供，不进数据库。Chart 会按命名空间白名单授予 CronJob 的 get/list/update 和 Job 的 create；白名单里的命名空间必须已经存在。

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

模式表在 `internal/store/pg/sql/`，启动时按文件名顺序迁移。`migrations/` 里的同名链接指向这些文件。`002_job_logs.sql` 给未完成的调度日志加了部分索引。

集群连接的 kubeconfig 路径、`apiServer`、in-cluster 和命名空间上限不能由 OPERATOR 修改。默认集群只在同名行不存在时插入，重启不会盖掉控制台里改过的白名单。手动执行器地址不能指向链路本地或云元数据，生产环境用 `ROUNDJOB_EXECUTOR_ADDRESS_ALLOWLIST` 收紧目标。细节见 [配置](docs/config.md) 和 [架构](docs/architecture.md)。

## English

RoundJob is a stateless Go admin that speaks the public XXL-JOB executor HTTP contract. PostgreSQL holds apps, jobs, dispatch logs, a small RBAC schema, and Kubernetes connection references. Redis holds the executor registry with TTL, the `lock:trigger:{jobId}:{fireTimeMs}` slot lock, and the round-robin cursors. Every replica runs the API, the XXL protocol, the scheduler tick, and the CronJob management plane. There is no leader election.

`APP_ROUND` increments `route:app:{appName}:rr`, so jobs that share an AppName spread across sorted live addresses. `JOB_ROUND` keeps a per-job cursor. `FAILOVER` heartbeats with `/beat` in address order. `BUSYOVER` calls `/idleBeat` with this job's id in that same order and triggers the first idle instance. If every instance is busy or the idle check fails, that fire fails instead of running on a busy executor. `idleBeat` is not cross-job load balancing. Set the job route to `BUSYOVER` in the console, or send `"routeStrategy": "BUSYOVER"`. See [architecture](docs/architecture.md) for failure metrics and the remaining gaps. Expired registry keys are not routed to.

The default executor trigger path is `/run` (xxl-job-core 2.x). xxl-job-core 3.5.0 uses `/trigger`, wraps callbacks as `{"callbackList":[...]}` with `logDateTime`, returns log payloads in `data`, and requires the `XXL-JOB-APPNAME` header on executor calls. RoundJob accepts both callback shapes and sends both log date spellings. Set `ROUNDJOB_EXECUTOR_TRIGGER_PATH=/trigger` for 3.5.0, or set `triggerPath` on one App when that executor differs from the process default. `bash scripts/xxl-core-it.sh` runs that stack.

`alarmEmail` is routing metadata only. RoundJob does not send mail. Set `ROUNDJOB_ALERT_WEBHOOK_URL` to POST a JSON event (job, app, log, email, author, code, message) to Alertmanager or another webhook when a trigger fails, a callback reports handle code 500 or higher, or an execution times out with 502. Lock conflicts and duplicate slots are not alerts.

`bash scripts/k8s-cronjob-it.sh` accepts CronJob list, get, update, suspend, resume, and trigger against a local kind cluster. RoundJob does not create or delete CronJob objects. See [docs/k8s-cronjob-it.md](docs/k8s-cronjob-it.md).

Production refuses to start with an empty access token unless `ROUNDJOB_ALLOW_EMPTY_ACCESS_TOKEN=true`. Secrets never go into Postgres: kubeconfig is a file path inside `ROUNDJOB_K8S_KUBECONFIG_DIR`, or the in-cluster service account when `ROUNDJOB_K8S_IN_CLUSTER=true`. The API does not return that path. Changing a cluster connection requires ADMIN. `ROUNDJOB_K8S_NAMESPACE_ALLOWLIST` is a hard cap on every cluster row. Manual executor addresses require ADMIN and are refused when they target link-local or metadata hosts; set `ROUNDJOB_EXECUTOR_ADDRESS_ALLOWLIST` to limit where the access token is sent. See [configuration](docs/config.md).

```bash
docker compose -f deploy/docker-compose.yml up --build
go test ./...
```

Console: <http://127.0.0.1:8080/> and the second replica on port 8081. Dev login `admin` / `admin`. Token in compose: `roundjob-dev-token`. OpenAPI: `/openapi.json`. Metrics: `/metrics`.

## License

Apache License 2.0. See [LICENSE](LICENSE).
