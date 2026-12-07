# 官方 xxl-job-core 联测

这条测试对着 **xxl-job-core 3.5.0**（Maven `com.xuxueli:xxl-job-core`）跑，不使用仓库里的 stub。执行器代码在 `test/xxl-core`，只调用 core 的公开 API，不把 GPL 源码拷进本仓库。RoundJob 仍是 Apache-2.0。

覆盖：

| 步骤 | 谁发起 | 路径 |
| --- | --- | --- |
| 注册 | 执行器 → RoundJob | `POST /xxl-job-admin/api/registry` |
| 触发 | RoundJob → 执行器 | `POST /trigger` |
| 回调 | 执行器 → RoundJob | `POST /xxl-job-admin/api/callback`，正文 `{"callbackList":[...]}` |
| idleBeat | RoundJob 客户端 → 执行器 | `POST /idleBeat`（触发前应成功，任务睡住时应失败，终止后再次成功） |
| BUSYOVER | RoundJob 调度 → 执行器 | 单台执行器：空闲时触发成功；睡住后再次触发失败，且调度日志没有执行地址 |
| 终止 | RoundJob → 执行器 | `POST /kill` |
| 拉日志 | RoundJob → 执行器 | `POST /log`，同时带 `logDateTim` 和 `logDateTime` |
| 摘除 | 执行器进程收到 SIGTERM | `POST /xxl-job-admin/api/registryRemove` |

`BUSYOVER` 会在这条联测里跑一遍。执行器只有一台：任务空闲时调度选中它并调用 `/trigger`；`demoJobHandler` 睡住后再次触发，`idleBeat` 失败，调度日志为失败且没有执行地址。多地址时跳过忙实例、失联地址的行为由 `go test ./...` 里的 stub 覆盖，这里不另起第二台官方执行器。

## 怎么跑

需要 Docker Compose。开发令牌是 `roundjob-dev-token`，登录是 `admin` / `admin`，和 `deploy/docker-compose.yml` 里的本地默认值相同。

```bash
bash scripts/xxl-core-it.sh
```

脚本会：

1. 用 `deploy/docker-compose.yml` 加上 `deploy/docker-compose.xxl-core.yml` 启动 PostgreSQL、Redis、两个调度副本，以及官方 core 执行器。覆盖层把 `ROUNDJOB_EXECUTOR_TRIGGER_PATH` 设为 `/trigger`。
2. 在同一网络里执行 `go test -tags integration ./test/xxlcore/`。
3. `docker compose stop -t 25 xxl-core`，等执行器的 shutdown hook 调用 `registryRemove`，再确认该 AppName 下没有地址。
4. 退出时 `down -v`。

stub 仍走原来的 `--profile demo`，不经过这个覆盖层。

只想把执行器留在前台看日志时：

```bash
docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.xxl-core.yml \
  --profile xxl-core up --build
```

执行器注册名是 `core-executor`，地址是 `http://xxl-core:9999/`。控制台在 <http://127.0.0.1:8080/>。

没有 Docker 时，`go test ./...` 仍包含协议单测（3.5.0 的 `callbackList`、`XXL-JOB-APPNAME`、`data` 载荷）。带 `integration` tag 但没设置 `ROUNDJOB_IT_URL` 的测试会跳过。

容器网络不可用时，可以用同一套测试打到本机进程：`mvn -f test/xxl-core package` 得到 jar，RoundJob 设置 `ROUNDJOB_EXECUTOR_TRIGGER_PATH=/trigger`，执行器的 `XXL_ADDRESS` 必须是调度进程能访问的地址。然后：

```bash
ROUNDJOB_IT_URL=http://127.0.0.1:8080 go test -tags integration -count=1 ./test/xxlcore/ -run 'TestOfficialXxlJobCore$'
# SIGTERM the jar so it calls registryRemove, then:
ROUNDJOB_IT_URL=http://127.0.0.1:8080 ROUNDJOB_IT_PHASE=remove go test -tags integration -count=1 ./test/xxlcore/ -run TestOfficialXxlJobCoreRegistryRemove
```

## 3.5.0 上核对过的差异

这些是读 3.5.0 `EmbedServer`、`ExecutorBiz`、`AdminBiz` 和 xxl-tool 2.5.2 的 HTTP 客户端之后改的，不是从 xxl-job-admin 抄来的。

- 触发路径是 `/trigger`，不是 `/run`。默认仍是 `/run`，以免 stub 和现有 demo 失效。
- 打到执行器的请求必须带 `XXL-JOB-ACCESS-TOKEN` 和 `XXL-JOB-APPNAME`，而且要和执行器配置一致。空 token 的 3.5.0 执行器会直接拒绝。
- 回调不是 JSON 数组，而是 `callbackList`。时间字段是 `logDateTime`。2.x 的数组和 `logDateTim` 仍然接受。
- 执行器成功体用 `data`，不是 `content`。拉日志先读 `data`。RoundJob 自己的响应两个字段都写。
- 注册和摘除的 URL 仍是 `/api/registry` 与 `/api/registryRemove`，字段仍是 `registryGroup` / `registryKey` / `registryValue`。xxl-tool 2.5.2 没有把服务名 `adminBiz` 加进路径。
