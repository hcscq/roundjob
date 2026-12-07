# 协议兼容

RoundJob 按公开的 XXL-JOB HTTP 契约实现，没有引入 xxl-job-core，也没有从 xxl-job-admin 派生代码。默认前缀是 `/xxl-job-admin`，与执行器配置 `xxl.job.admin.addresses=http://host:8080/xxl-job-admin` 对齐。

执行器调用调度中心：

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `{prefix}/api/registry` | 刷新注册 TTL |
| POST | `{prefix}/api/registryRemove` | 立刻摘除 |
| POST | `{prefix}/api/callback` | 回写执行结果 |

调度中心调用执行器：

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `{address}/run` | xxl-job-core 2.x 的触发路径，也是 RoundJob 默认值 |
| POST | `{address}/trigger` | xxl-job-core 3.5.0 的触发路径。把 `ROUNDJOB_EXECUTOR_TRIGGER_PATH` 设为 `/trigger` |
| POST | `{address}/beat` | FAILOVER 心跳 |
| POST | `{address}/idleBeat` | BUSYOVER。正文只有当前任务的 `jobId`。`code=200` 表示这个任务空闲；其它业务码表示忙或拒绝。传输失败则跳过该地址。这不是实例级负载 |
| POST | `{address}/kill` | 控制台「终止」 |
| POST | `{address}/log` | 控制台滚动日志 |

请求头：

- `Content-Type: application/json;charset=UTF-8`
- `XXL-JOB-ACCESS-TOKEN`：服务端配置了 token 时必填。生产环境默认拒绝空 token 启动，除非显式设置 `ROUNDJOB_ALLOW_EMPTY_ACCESS_TOKEN=true`。
- `XXL-JOB-APPNAME`：RoundJob 调用执行器时带上该任务的 AppName。xxl-job-core 3.5.0 在执行器侧同时检查这个头和 access token，缺一不可，且必须与执行器自己的 `appname`、`accessToken` 一致。2.x 执行器忽略这个头。执行器注册和回调时也会带上它；RoundJob 只把它当作附加头，鉴权仍以 access token 为准。

业务成功与失败都用 HTTP 200。2.x 正文是 `{"code":200|500,"msg":null|"...","content":...}`。3.5.0 的 `Response` 把载荷放在 `data`，成功时 `msg` 为 `"Success"`。RoundJob 的响应同时写 `content` 和 `data`。读取执行器响应时，有 `data` 用 `data`，否则用 `content`。执行器把非 200 的 HTTP 状态当成传输失败。

## 字段名

触发请求使用 `logDateTime`（有 e）和 `executorParams`（复数）。这和 2.2+ 以及 3.5.0 的触发体一致。

回调和拉日志有两套拼写：

- 2.x：`logDateTim`（没有第二个 e）
- 3.5.0：`logDateTime`

RoundJob 两种都接受。拉日志时两个字段都带上同一个触发毫秒，避免 3.5.0 去 `1970-01-01` 目录找日志。调度日志按 `logId` 更新。

`/run` 与 `/trigger` 不是一回事。3.5.0 的 `ExecutorBiz.trigger` 只挂在 `/trigger`；请求 `/run` 会得到 `uri-mapping(/run) not found`。2.x 仍是 `/run`。默认保持 `/run`，这样仓库里的 stub 不用改。官方 core 联测的 compose 覆盖层把路径设成 `/trigger`。

## 注册

```json
{"registryGroup":"EXECUTOR","registryKey":"sample-executor","registryValue":"http://10.0.0.1:9999/"}
```

Redis：

- `registry:{appName}`：地址集合
- `registry:inst:{app}:{addr}`：带 TTL 的实例键，默认 90 秒

TTL 到期后地址不可路由，即使集合里还留着也会在列举时删掉。执行器应在 TTL 之内重复注册。官方执行器大约 30 秒一次，默认 90 秒 TTL 留有余量。

## 回调

2.x 是数组：

```json
[{"logId":1,"logDateTim":1700000000000,"handleCode":200,"handleMsg":"ok"}]
```

xxl-job-core 3.5.0 是对象，时间字段带第二个 e：

```json
{"callbackList":[{"logId":1,"logDateTime":1700000000000,"handleCode":200,"handleMsg":"ok"}]}
```

两条路径都是 `POST {prefix}/api/callback`。空列表会失败，执行器可以重试。

## 本仓库的验证执行器

`cmd/stub-executor` 实现上述路径，并在 `/run` 成功返回后回调。`/idleBeat` 在该 `jobId` 的触发已被接受、回调尚未发出时返回 500，正文说明任务正在执行。测试可以用 `SetBusy` 把某个 jobId 固定成忙。Handler 名为 `fail` 时回调 `handleCode=500`；名为 `deny` 时 `/run` 直接返回 500，并且不会把该 jobId 标成忙。

官方 xxl-job-core 3.5.0 执行器同样可用。`xxl.job.admin.addresses` 指到 RoundJob，`xxl.job.accessToken` 与 `ROUNDJOB_ACCESS_TOKEN` 一致，`xxl.job.executor.appname` 与控制台里的 AppName 一致，并把 `ROUNDJOB_EXECUTOR_TRIGGER_PATH` 设为 `/trigger`。跑法见 [官方 core 联测](xxl-core-it.md)。2.x 执行器保持默认 `/run`。

## 明确不做

- GLUE 源码任务，只接受 `BEAN`
- 子任务 / DAG
- 分片广播、一致性哈希、LFU、LRU、按权重或实例负载路由
- 调度过期后的「立即执行一次」补跑
- 把 Kubernetes CronJob 当成 XXL 任务
