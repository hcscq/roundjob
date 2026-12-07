# 架构

RoundJob 的每个副本都是同一个无状态进程，同时承担四件事：

- 控制台 HTTP API 与内嵌页面
- XXL-JOB 执行器协议（注册、摘除、回调）
- 每秒一次的调度 tick
- Kubernetes CronJob 管理面（只改对象，不算 cron）

权威状态不在进程里。

| 存储 | 内容 |
| --- | --- |
| PostgreSQL | 执行器、任务、调度日志、用户与角色权限、Kubernetes 连接引用 |
| Redis | 执行器注册与 TTL、触发锁、路由游标 |

进程重启或扩容不需要选主。两副本在同一秒都可能认为任务到期，防重靠两道独立检查，而不是 Raft：

1. `SET lock:trigger:{jobId}:{fireTimeMs} NX EX`（默认 60 秒）。没抢到锁的副本跳过这个触发槽。
2. `job_logs (job_id, trigger_time_ms)` 唯一索引。插入冲突则放弃，不再调用执行器。

错过的秒按 `DO_NOTHING` 处理，不补跑。各副本的 `ROUNDJOB_TIMEZONE` 必须一致，时钟也需要大致对齐。

## 路由

地址在取模前按字符串排序，保证每个副本看到同一顺序。过期的 `registry:inst:*` 不会进入列表。

- `APP_ROUND`：`INCR route:app:{appName}:rr`。同一个 AppName 下的所有任务共用游标，因此同一时刻的一批任务会摊到多台执行器。
- `JOB_ROUND`：`INCR route:job:{jobId}:rr`。每个任务自己的游标从 0 开始，多个任务的第一次触发都会落到排序后的第一台。XXL-JOB 的 `ROUND` 在这里记成 `JOB_ROUND`。
- `RANDOM`：在存活地址里随机选一台。
- `FAILOVER`：按排序依次 `POST /beat`，第一台心跳成功后再 `POST` 触发路径。这不是跨任务的负载均衡。
- `BUSYOVER`：按同一排序依次 `POST /idleBeat`，正文只有当前任务的 `jobId`。第一台返回 `code=200` 的地址才会收到触发。业务码不是 200（这台正忙或拒绝了空闲检查）或者传输失败，都跳过该地址。一台执行器自己的 HTTP 超时只跳过这一台；调度请求的 context 取消则会停止后续探测。

控制台任务表单的路由下拉，或 API 字段 `routeStrategy`（大小写不敏感，存成 `BUSYOVER`）都可以选用。

都不空闲时本次触发失败，**不会**改派到一台正忙的执行器。至少一台返回了非 200 时，日志里的错误是 `no idle executor (busyover)`，指标记为 `failure`。每一台都在拿到业务码之前失败时，错误是 `no live executor (busyover)`，指标记为 `no_executor`。`failRetryCount` 会把整轮探测再做一遍，成功后才 `POST` 触发路径。

`idleBeat` 只回答「这个 jobId 在这台执行器上是否空闲」。两个 `BUSYOVER` 任务可以同时选中排序后的第一台空闲实例。它不是 CPU、队列长度，也不是跨任务负载均衡。

还没做、或和触发之间有空隙的地方：

- 探测是串行的，超时用 `ROUNDJOB_EXECUTOR_HTTP_TIMEOUT`。一台一直不回包的地址会拖住它后面的地址。
- `idleBeat` 成功和真正的触发 POST 之间，执行器可能变忙。阻塞策略这时才由执行器处理，RoundJob 不会再查一次。
- 官方 core 联测只有一台执行器，用来核对「空闲则触发、忙则失败且不再调用触发路径」。多地址时跳过忙实例由 stub 测试覆盖。
- 不做分片广播、一致性哈希、LFU、LRU，也不按权重或实例负载路由。

`failRetryCount` 是同一次调度日志里的额外 HTTP 尝试。轮询策略每次重试都会再次 `INCR`。`FAILOVER` 和 `BUSYOVER` 每次重试都会重新探测，不移动轮询游标。阻塞策略原样放进触发请求，由执行器自己处理；只有选中地址之后才会发出触发。

## Kubernetes

`/k8s/cronjobs` 只做 list、get、suspend、resume、按模板创建 Job，以及修改 schedule、`timeZone`、并发策略和历史限制。不创建、也不删除 CronJob 对象。真正按点创建 Job 仍由 kube-controller-manager 完成。编辑表单通过 `GET /k8s/cron/next` 预览接下来几次触发，用的是同一套校验：5 段或标准宏（含 `@every`），拒绝 schedule 里的 `TZ=` / `CRON_TZ=`，拒绝 timeZone `Local`。timeZone 留空和更新一样会清掉 `spec.timeZone`，预览这时按 RoundJob 进程的本地时区计算。这不是执行器任务的 Quartz 接口 `/api/cron/next`。历史限制从对象读出再提交；JSON 里省略这两个字段则保持原值。控制台用两个顶级菜单把两套运行时分开，不发明统一的调度语义。

集群表只存名称、API Server 地址、kubeconfig **文件路径**、是否 in-cluster、命名空间白名单。Token 和证书如果出现在请求体里会被拒绝。

Helm 给 ServiceAccount 绑定 `cronjobs` 的 get/list/update 和 `jobs` 的 create。白名单是具体命名空间时，在那些已经存在的命名空间里建 RoleBinding；包含 `*` 时用 ClusterRoleBinding。空名单不建绑定。验收方式见 [Kubernetes CronJob 验收](k8s-cronjob-it.md)。

## 指标

每个副本在 `/metrics` 暴露：

- `roundjob_trigger_total{result}`：触发次数，可按 `rate()` 看 QPS
- `roundjob_trigger_failures_total`
- `roundjob_lock_conflicts_total`
- `roundjob_registry_instances`
- `roundjob_jobs_enabled`
- `roundjob_callback_total`
- `roundjob_trigger_duration_seconds`
- `roundjob_scheduler_tick_duration_seconds`

日志是 JSON，带 `instance`、`jobId`、`logId`、`addr`、`code`。
