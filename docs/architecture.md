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

`BUSYOVER` 不做。官方语义是按任务 id 调 `idleBeat`，不能当成实例级负载均衡。

`failRetryCount` 是同一次调度日志里的额外 HTTP 尝试。轮询策略每次重试都会再次 `INCR`。阻塞策略原样放进触发请求，由执行器自己处理。

## Kubernetes

`/k8s/cronjobs` 只做 list、get、suspend、resume、按模板创建 Job，以及修改 schedule、`timeZone`、并发策略和历史限制。不创建、也不删除 CronJob 对象。Cron 的计算留在 kube-controller-manager。schedule 是 Kubernetes 的 5 段表达式或标准宏（含 `@every`），不是 Quartz，也不能写 `TZ=` / `CRON_TZ=`；时区放在 `spec.timeZone`。控制台用两个顶级菜单把两套运行时分开，不发明统一的调度语义。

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
