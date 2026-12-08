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
| Redis | 执行器注册与 TTL、触发锁、路由游标、`registry:expiry` 存活计数 |

进程重启或扩容不需要选主。两副本在同一秒都可能认为任务到期，防重靠两道独立检查，而不是 Raft：

1. `SET lock:trigger:{jobId}:{fireTimeMs} NX EX`（默认 60 秒）。没抢到锁的副本跳过这个触发槽。
2. `job_logs (job_id, trigger_time_ms)` 唯一索引。插入冲突则放弃，不再调用执行器。

错过的秒按 `DO_NOTHING` 处理，不补跑。各副本的 `ROUNDJOB_TIMEZONE` 必须一致，时钟也需要大致对齐。

每秒的 tick 只负责挑出到期任务并放进有界队列（默认 64 个 worker、512 个排队位置）。执行器 HTTP 还没返回时，下一秒仍会继续入队。队列满的任务记为 `shed`，这一秒不再补跑。防重仍是上面的两道检查，慢调用不会让同一槽触发两次。

进程收到 SIGINT 或 SIGTERM 后停止入队，并在 `ROUNDJOB_SHUTDOWN_DRAIN`（默认 30 秒）内等待已经排队的触发。超时后取消这些调用，再关闭 HTTP。Quartz 表达式按任务的 `id`、表达式和 `updated_at` 缓存，任务更新后下一次 tick 重新解析。

`job_logs` 里尚未完成的行有两个部分索引，供每 15 秒的超时扫描使用，避免每次扫完整张表。`ROUNDJOB_LOG_RETENTION`（默认 30 天）到点后按批删除更早的日志。设为 `0s` 则保留全部。这是清理，不是归档表；要留档就在窗口结束前导出。

## 路由

地址在取模前按字符串排序，保证每个副本看到同一顺序。过期的 `registry:inst:*` 不会进入列表。列出实例时用一次 pipeline 读取 TTL，只有确认键仍然不存在才会从集合里删掉，避免把刚刚重新注册的地址摘掉。`/api/stats` 的在线数读 `registry:expiry`（member 为 app 和地址，score 为过期时刻），不再对整个库做 `SCAN`。升级后计数会跟着下一次心跳补齐。

- `APP_ROUND`：`INCR route:app:{appName}:rr`。同一个 AppName 下的所有任务共用游标，因此同一时刻的一批任务会摊到多台执行器。
- `JOB_ROUND`：`INCR route:job:{jobId}:rr`。每个任务自己的游标从 0 开始，多个任务的第一次触发都会落到排序后的第一台。XXL-JOB 的 `ROUND` 在这里记成 `JOB_ROUND`。
- `RANDOM`：在存活地址里随机选一台。
- `FAILOVER`：按排序依次 `POST /beat`，第一台心跳成功后再 `POST` 触发路径。这不是跨任务的负载均衡。
- `BUSYOVER`：按同一排序依次 `POST /idleBeat`，正文只有当前任务的 `jobId`。第一台返回 `code=200` 的地址才会收到触发。业务码不是 200（这台正忙或拒绝了空闲检查）或者传输失败，都跳过该地址。一台执行器自己的 HTTP 超时只跳过这一台；调度请求的 context 取消则会停止后续探测。

控制台任务表单的路由下拉，或 API 字段 `routeStrategy`（大小写不敏感，存成 `BUSYOVER`）都可以选用。

都不空闲时本次触发失败，**不会**改派到一台正忙的执行器。至少一台返回了非 200 时，日志里的错误是 `no idle executor (busyover)`，指标记为 `failure`。每一台都在拿到业务码之前失败时，错误是 `no live executor (busyover)`，指标记为 `no_executor`。`failRetryCount` 会再探一次还没失败过的地址。心跳失败、空闲检查传输失败，或触发 POST 没有成功的地址，同一次调度日志里的后续尝试不会再打。仅回答「正忙」的地址还可以再探，因为它可能已经空闲。成功后才 `POST` 触发路径。

`idleBeat` 只回答「这个 jobId 在这台执行器上是否空闲」。两个 `BUSYOVER` 任务可以同时选中排序后的第一台空闲实例。它不是 CPU、队列长度，也不是跨任务负载均衡。

还没做、或和触发之间有空隙的地方：

- 探测是串行的，超时用 `ROUNDJOB_EXECUTOR_HTTP_TIMEOUT`。一台一直不回包的地址会拖住它后面的地址。
- `idleBeat` 成功和真正的触发 POST 之间，执行器可能变忙。阻塞策略这时才由执行器处理，RoundJob 不会再查一次。
- 官方 core 联测只有一台执行器，用来核对「空闲则触发、忙则失败且不再调用触发路径」。多地址时跳过忙实例由 stub 测试覆盖。
- 不做分片广播、一致性哈希、LFU、LRU，也不按权重或实例负载路由。

`failRetryCount` 是同一次调度日志里的额外 HTTP 尝试。轮询策略每次重试都会再次 `INCR`，但会跳过这次已经触发失败的地址。`FAILOVER` 和 `BUSYOVER` 不移动轮询游标，后续尝试也不再联系已经失败的节点。阻塞策略原样放进触发请求，由执行器自己处理；只有选中地址之后才会发出触发。

执行器回调如果发现 `handle_code` 已经不是 0，不会覆盖那一行。HTTP 仍返回 code 200 和 `log already finished`，避免执行器无限重试。调度日志和 HTTP 访问日志的 `instance` 只出现一次：进程 logger 上已经带了这个字段。

## Kubernetes

`/k8s/cronjobs` 只做 list、get、suspend、resume、按模板创建 Job，以及修改 schedule、`timeZone`、并发策略和历史限制。不创建、也不删除 CronJob 对象。真正按点创建 Job 仍由 kube-controller-manager 完成。编辑表单通过 `GET /k8s/cron/next` 预览接下来几次触发，用的是同一套校验：5 段或标准宏（含 `@every`），拒绝 schedule 里的 `TZ=` / `CRON_TZ=`，拒绝 timeZone `Local`。timeZone 留空和更新一样会清掉 `spec.timeZone`，预览这时按 RoundJob 进程的本地时区计算。这不是执行器任务的 Quartz 接口 `/api/cron/next`。历史限制从对象读出再提交；JSON 里省略这两个字段则保持原值。控制台用两个顶级菜单把两套运行时分开，不发明统一的调度语义。

集群表只存名称、可选的 API Server 地址、kubeconfig **文件路径**、是否 in-cluster、命名空间白名单。Token 和证书如果出现在请求体里会被拒绝。HTTP 响应不返回路径。加载 kubeconfig 时不会把 `apiServer` 当成 client-go 的 master URL，因此文件里的 token 或证书不会被送到另一台主机。路径必须在 `ROUNDJOB_K8S_KUBECONFIG_DIR` 内。每个集群的 clientset 会按连接内容缓存，更新或删除该行时丢掉缓存，下一次请求再建立。执行器 HTTP 客户端把每个主机的空闲连接池提高到 32，避免多任务打同一台执行器时反复拨号。

`ROUNDJOB_K8S_NAMESPACE_ALLOWLIST` 是每条连接的硬上限，和库里的白名单求交。OPERATOR 的 `k8s:write` 只能改 CronJob。改连接要 `k8s:admin`（ADMIN 的 `*`）。in-cluster 只有进程自己打开了 `ROUNDJOB_K8S_IN_CLUSTER` 才接受。

启动时的默认连接是 `INSERT ... ON CONFLICT (name) DO NOTHING`。先启动的副本写下种子行，其他副本读到同一行，谁都不会在重启时覆盖控制台编辑。两个副本同时第一次启动也不会再因为唯一约束冲突退出。

Helm 给 ServiceAccount 绑定 `cronjobs` 的 get/list/update 和 `jobs` 的 create。白名单是具体命名空间时，在那些已经存在的命名空间里建 RoleBinding；包含 `*` 时用 ClusterRoleBinding。空名单不建绑定。验收方式见 [Kubernetes CronJob 验收](k8s-cronjob-it.md)。

## 执行器地址

手动地址和注册地址在带上 `XXL-JOB-ACCESS-TOKEN` 之前都会检查。链路本地地址（含 `169.254.169.254`）、`fd00:ec2::254`、`100.100.100.200`、`metadata.google.internal`、未指定地址和组播一律拒绝，允许名单不能把它们加回去。DNS 结果里只要有一个地址违规，这次调用就不会发出。拨号使用已经检查过的 IP，避免检查和连接之间换解析。

生产环境默认拒绝环回地址，除非 `ROUNDJOB_EXECUTOR_ALLOW_LOOPBACK=true`，或允许名单明确写了环回网段。允许名单为空时，其余公网和内网地址仍然可以调用，避免把已经在用的手动地址全部打断。执行器请求不使用进程的 HTTP 代理。

新建或修改手动地址需要 `job:admin`。OPERATOR 仍可用 `job:write` 管理自动注册的执行器；只改手动执行器的标题、且地址列表不变时也不需要 `job:admin`。

访问令牌仍然是整个集群一份。按执行器分开发令牌不在这次改动里。

调度日志里的触发说明和回调说明最长约 4000 字节，截断落在 UTF-8 字符边界上，避免 PostgreSQL 拒绝非法 UTF-8 后执行器无限重试回调。

创建任务时如果 `appName` 不存在，存储层返回无效引用，API 是 400 `referenced app does not exist`。删除仍被任务引用的执行器仍是 409 `still referenced by jobs`。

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

日志是 JSON，带 `instance`、`jobId`、`logId`、`addr`、`code`。写操作另外打一条 `audit=true`，带 `actor`、`role`、`action`、`target`。

## 告警与账号

`alarmEmail` 不发信。配置了 `ROUNDJOB_ALERT_WEBHOOK_URL` 时，触发失败（锁冲突和重复槽除外）、回调 `handleCode >= 500`、以及执行超时 `502` 会异步 POST JSON。拨号和执行器一样拒绝链路本地与云元数据。

控制台用户存在 PostgreSQL。ADMIN 管理账号，任何已登录用户可以改自己的密码。登录按 IP 和账号计数，限流状态在 Redis，用户不存在时仍做一次 bcrypt 比较。不能删除或降级最后一个 ADMIN。

每个执行器可以有自己的 `triggerPath`。空值沿用 `ROUNDJOB_EXECUTOR_TRIGGER_PATH`。注册地址和手动地址会去掉末尾的 `/`，避免同一台执行器在 Redis 里占两个键。调度日志的 `attempt` 记下这次触发实际打到第几次，清理按 `trigger_time` 从旧到新删。
