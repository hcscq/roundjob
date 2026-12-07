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
| POST | `{address}/run` | 默认触发路径，可用 `ROUNDJOB_EXECUTOR_TRIGGER_PATH` 改成别的路径 |
| POST | `{address}/beat` | FAILOVER 心跳 |
| POST | `{address}/idleBeat` | 客户端已实现；路由不用它 |
| POST | `{address}/kill` | 控制台「终止」 |
| POST | `{address}/log` | 控制台滚动日志 |

请求头：

- `Content-Type: application/json;charset=UTF-8`
- `XXL-JOB-ACCESS-TOKEN`：服务端配置了 token 时必填。生产环境默认拒绝空 token 启动，除非显式设置 `ROUNDJOB_ALLOW_EMPTY_ACCESS_TOKEN=true`。

业务成功与失败都用 HTTP 200，正文是 `{"code":200|500,"msg":null|"...","content":...}`。执行器把非 200 的 HTTP 状态当成传输失败。

## 字段名

触发请求使用 `logDateTime`（有 e）和 `executorParams`（复数）。回调和拉日志使用历史拼写 `logDateTim`（没有第二个 e）。调度日志按 `logId` 更新；`logDateTim` 会原样接收并在拉日志时回传给执行器。

`/run` 与部分第三方执行器的 `/trigger` 不是一回事。接入前对照目标 xxl-job-core 版本确认触发路径，需要时把 `ROUNDJOB_EXECUTOR_TRIGGER_PATH` 设为 `/trigger`。

## 注册

```json
{"registryGroup":"EXECUTOR","registryKey":"sample-executor","registryValue":"http://10.0.0.1:9999/"}
```

Redis：

- `registry:{appName}`：地址集合
- `registry:inst:{app}:{addr}`：带 TTL 的实例键，默认 90 秒

TTL 到期后地址不可路由，即使集合里还留着也会在列举时删掉。执行器应在 TTL 之内重复注册。官方执行器大约 30 秒一次，默认 90 秒 TTL 留有余量。

## 回调

```json
[{"logId":1,"logDateTim":1700000000000,"handleCode":200,"handleMsg":"ok"}]
```

## 本仓库的验证执行器

`cmd/stub-executor` 实现上述路径，并在 `/run` 成功返回后回调。Handler 名为 `fail` 时回调 `handleCode=500`；名为 `deny` 时 `/run` 直接返回 500。

也可以把官方 sample executor 的 `xxl.job.admin.addresses` 指到 RoundJob，`xxl.job.accessToken` 与 `ROUNDJOB_ACCESS_TOKEN` 保持一致，`xxl.job.executor.appname` 与控制台里的 AppName 保持一致。

## 明确不做

- GLUE 源码任务，只接受 `BEAN`
- 子任务 / DAG
- `BUSYOVER`、分片广播、一致性哈希、LFU、LRU
- 调度过期后的「立即执行一次」补跑
- 把 Kubernetes CronJob 当成 XXL 任务
