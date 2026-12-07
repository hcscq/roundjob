# 配置

全部通过环境变量。同一集群的副本必须共用数据库、Redis、访问令牌和会话密钥，时区也要相同。

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `ROUNDJOB_ENV` | `development` | `production` 时拒绝空访问令牌、空会话密钥，以及默认管理员口令 |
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
| `ROUNDJOB_XXL_PREFIX` | `/xxl-job-admin` | 不能是 `/api` 或 `/k8s` |
| `ROUNDJOB_EXECUTOR_TRIGGER_PATH` | `/run` | 执行器触发路径。2.x 用 `/run`，xxl-job-core 3.5.0 用 `/trigger` |
| `ROUNDJOB_EXECUTOR_HTTP_TIMEOUT` | `3s` | 调用执行器的 HTTP 超时 |
| `ROUNDJOB_TIMEZONE` | `Local` | Quartz 表达式按这个时区解释，例如 `Asia/Shanghai` 或 `UTC` |
| `ROUNDJOB_LOG_LEVEL` | `info` | `debug` `info` `warn` `error` |
| `ROUNDJOB_K8S_ENABLED` | `true` | `false` 时 `/k8s/*` 返回 503 |
| `ROUNDJOB_K8S_KUBECONFIG` | 空 | 文件路径。设置后启动时写入名为 `ROUNDJOB_K8S_DEFAULT_CLUSTER` 的连接引用 |
| `ROUNDJOB_K8S_IN_CLUSTER` | `false` | 使用 Pod 的 ServiceAccount |
| `ROUNDJOB_K8S_DEFAULT_CLUSTER` | `default` | |
| `ROUNDJOB_K8S_NAMESPACE_ALLOWLIST` | 空 | 逗号分隔，`*` 表示不限制。空名单会拒绝 CronJob 操作。in-cluster 时 Helm 只在这些命名空间（或 `*` 的全集群）授予 batch 权限，命名空间必须已经存在 |
| `ROUNDJOB_INSTANCE_ID` | 主机名-pid | 日志与响应头 `X-Roundjob-Instance` |

Compose 示例把访问令牌设成 `roundjob-dev-token`，这是显式配置，不是程序里写死的生产默认值。

Kubernetes 连接引用的敏感材料只能来自 kubeconfig 文件或 Pod 的 ServiceAccount。API 若收到 `token`、`bearerToken`、`kubeconfig`、`clientCertificate`、`password` 字段会直接 400。
