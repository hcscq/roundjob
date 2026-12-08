# 配置

全部通过环境变量。同一集群的副本必须共用数据库、Redis、访问令牌和会话密钥，时区也要相同。

已经写上、但无法解析的整数、布尔或时长不会悄悄退回默认值。`Validate` 在开发和生产环境都会因此拒绝启动，错误里带上变量名和原始值。空值仍然使用默认。`ROUNDJOB_LOG_LEVEL` 只能是 `debug`、`info`、`warn` 或 `error`。

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `ROUNDJOB_ENV` | `development` | 只能是 `development`、`dev`、`production`、`prod`。其它值（例如 `staging`、`prd`）拒绝启动，不会当成 development。`production`/`prod` 时拒绝空访问令牌、空会话密钥，以及默认管理员口令 |
| `ROUNDJOB_HTTP_ADDR` | `:8080` | 监听地址 |
| `ROUNDJOB_DATABASE_URL` | 空 | PostgreSQL URL，必填 |
| `ROUNDJOB_REDIS_ADDR` | 空 | `host:port` 或 `redis://` URL，必填 |
| `ROUNDJOB_REDIS_PASSWORD` | 空 | |
| `ROUNDJOB_REDIS_DB` | `0` | |
| `ROUNDJOB_ACCESS_TOKEN` | 空 | 对应执行器 `xxl.job.accessToken`。生产环境空值会拒绝启动 |
| `ROUNDJOB_ALLOW_EMPTY_ACCESS_TOKEN` | `false` | 仅在明确接受无令牌执行器流量时设为 `true` |
| `ROUNDJOB_ADMIN_USER` | `admin` | 仅在用户表为空时创建 |
| `ROUNDJOB_ADMIN_PASSWORD` | 空 | 开发环境空值会落成 `admin` 并打警告。生产环境禁止空值和 `admin` |
| `ROUNDJOB_SESSION_SECRET` | 开发用内置值 | 生产至少 16 字符。副本之间必须相同 |
| `ROUNDJOB_SESSION_TTL` | `24h` | |
| `ROUNDJOB_REGISTRY_TTL` | `90s` | 注册心跳寿命 |
| `ROUNDJOB_TRIGGER_LOCK_TTL` | `60s` | `lock:trigger:{jobId}:{fireTimeMs}` |
| `ROUNDJOB_SHUTDOWN_DRAIN` | `30s` | 收到 SIGINT/SIGTERM 后不再接收新的触发，并等待已经排队的触发结束。到时仍未结束的调用会被取消。至少按这个值等待；`0` 或空值按 30s |
| `ROUNDJOB_LOG_RETENTION` | `720h` | 调度日志保留多久。扫描超时的同一轮会按批删除 `trigger_time` 更早的 `job_logs`。`0s` 表示不删除。需要归档时在这个窗口之前自行导出；进程只做清理，不另建归档表 |
| `ROUNDJOB_XXL_PREFIX` | `/xxl-job-admin` | 不能是 `/api` 或 `/k8s` |
| `ROUNDJOB_EXECUTOR_TRIGGER_PATH` | `/run` | 执行器触发路径。2.x 用 `/run`，xxl-job-core 3.5.0 用 `/trigger`。某个执行器可以在 App 上单独设置 `triggerPath`；留空则用这个全局值 |
| `ROUNDJOB_ALERT_WEBHOOK_URL` | 空 | 触发失败（不含锁冲突和重复槽）、回调 `handleCode >= 500`，或执行超时 `502` 时，异步 POST 一段 JSON。字段是 `jobId`、`appName`、`logId`、`alarmEmail`、`author`、`code`、`msg`。拨号沿用执行器地址策略，拒绝链路本地和云元数据。空值表示不发送 |
| `ROUNDJOB_ALERT_WEBHOOK_TIMEOUT` | `5s` | 上面这条 webhook 的超时。只有 URL 非空时才必须为正 |
| `ROUNDJOB_EXECUTOR_HTTP_TIMEOUT` | `3s` | 调用执行器的 HTTP 超时 |
| `ROUNDJOB_TIMEZONE` | `Local` | Quartz 表达式按这个时区解释，例如 `Asia/Shanghai` 或 `UTC` |
| `ROUNDJOB_LOG_LEVEL` | `info` | `debug` `info` `warn` `error` |
| `ROUNDJOB_K8S_ENABLED` | `true` | `false` 时 `/k8s/*` 返回 503，包括 `/k8s/clusters` |
| `ROUNDJOB_K8S_KUBECONFIG` | 空 | 绝对路径。只在名为 `ROUNDJOB_K8S_DEFAULT_CLUSTER` 的行还不存在时写入。重启不会覆盖控制台改过的行 |
| `ROUNDJOB_K8S_KUBECONFIG_DIR` | kubeconfig 所在目录 | kubeconfig 文件必须落在这个目录里（`Clean` 之后的路径前缀，拒绝 `..` 和 `/dir-evil`）。API 与进程加载都会检查。文件和目录上的符号链接会先解开再比较，所以 `/var/run` 指向 `/run` 时仍然算在目录内；链到目录外则拒绝。client-go 打开的是解开后的文件，缓存键带上文件修改时间，Secret 轮换后会重新加载 |
| `ROUNDJOB_K8S_IN_CLUSTER` | `false` | 为 `true` 时才允许使用 Pod 的 ServiceAccount。控制台不能在进程未开启时把某条连接改成 in-cluster |
| `ROUNDJOB_K8S_DEFAULT_CLUSTER` | `default` | |
| `ROUNDJOB_K8S_NAMESPACE_ALLOWLIST` | 空 | 进程级硬上限，不是只在启动时种进数据库的种子。每条连接的白名单都会和它求交。空名单拒绝全部 CronJob 操作。连接上写 `*` 且这里不是 `*` 时，保存结果是这个上限本身，调用时也不会列出上限之外的命名空间。`*` 表示进程不额外限制。in-cluster 时 Helm 按同一份名单授予 batch 权限，命名空间必须已经存在 |
| `ROUNDJOB_EXECUTOR_ADDRESS_ALLOWLIST` | 空 | 手动地址在保存时检查，自动注册地址在 `/api/registry` 时检查，拨号前再检查一次。空名单允许除链路本地、云元数据、未指定地址和组播以外的主机，因此现有的内网执行器不用改配置。条目是主机名、IP 或 CIDR，不能把 `169.254.169.254`、`fd00:ec2::254`、`100.100.100.200` 或 `metadata.google.internal` 重新放行。生产环境应写成执行器所在的网段 |
| `ROUNDJOB_EXECUTOR_ALLOW_LOOPBACK` | 非生产为 `true`，生产为 `false` | 空名单时是否允许 `127.0.0.0/8` 和 `::1`。允许名单里写明 `127.0.0.0/8` 时，即使这个值为 false 也可以访问环回。执行器调用不走 `HTTP_PROXY` / `HTTPS_PROXY` |
| `ROUNDJOB_INSTANCE_ID` | 主机名-pid | 日志与响应头 `X-Roundjob-Instance` |

Compose 示例把访问令牌设成 `roundjob-dev-token`，这是显式配置，不是程序里写死的生产默认值。

Kubernetes 连接引用的敏感材料只能来自 kubeconfig 文件或 Pod 的 ServiceAccount。API 若收到 `token`、`bearerToken`、`kubeconfig`、`clientCertificate`、`password` 字段会直接 400。响应不返回 `kubeconfigPath`，只返回 `kubeconfigConfigured`。编辑时路径留空会保留原来的文件。`apiServer` 不能把 kubeconfig 里的地址改到另一台服务器上再沿用其中的 token 或证书；留空则使用文件里的地址。

创建、修改、删除集群连接需要 `k8s:admin`。ADMIN 角色的 `*` 包含这项权限。OPERATOR 仍有 `k8s:write`，可以暂停、恢复、修改和触发 CronJob，但不能改连接。

手动录入执行器地址（`addressType=1`）会收到集群访问令牌。只有 `job:admin`（同样由 ADMIN 的 `*` 覆盖）能新建或修改这类地址；权限先于地址检查。危险目的地在保存、注册和拨号时都会拒绝。调度日志、BUSYOVER 轨迹和回调文本按 UTF-8 截断，无效字节会换成替换字符，不会把半个字符写进 PostgreSQL。

`alarmEmail` 只是告警路由元数据，会放进 webhook JSON。RoundJob 没有内置 SMTP。要真正通知，把 `ROUNDJOB_ALERT_WEBHOOK_URL` 指到 Alertmanager 或其它 webhook。控制台登录按 IP 和账号限流；用户不存在时仍做一次等时的 bcrypt 比较。用户管理接口只有 ADMIN 能调用（`user:admin`，由 ADMIN 的 `*` 覆盖），任何已登录用户都可以 `POST /api/me/password`。不能删除或降级最后一个 ADMIN。写操作会打 `audit=true` 的 JSON 日志，带 `actor`、`role`、`action`、`target`。

默认集群行使用 `INSERT ... ON CONFLICT (name) DO NOTHING`。多副本同时启动不会因为冲突退出，也不会在每次重启时盖掉控制台改过的白名单或 kubeconfig 路径。要让新的环境变量生效，在控制台改这条连接，或删掉该行后重启。进程白名单仍然是硬上限，所以库里留下的 `*` 也不能超出 `ROUNDJOB_K8S_NAMESPACE_ALLOWLIST`。
