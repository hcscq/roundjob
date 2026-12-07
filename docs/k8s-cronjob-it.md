# Kubernetes CronJob 验收

这条测试把 RoundJob 的 `/k8s/cronjobs` 打到一个本机 kind 集群上。客户端是 `cronjob.RealFactory(policy)`，和 `cmd/scheduler` 用的是同一个加载逻辑：kubeconfig 必须在允许目录内，并且不会用请求里的 `apiServer` 改写文件中的地址。进程白名单在测试里是 `*`，单条连接的白名单仍然是测试命名空间。fake client 单测仍然留在 `go test ./...` 里，不代替这次验收。

RoundJob 不创建、也不删除 CronJob 对象。验收覆盖代码实际提供的操作：

| 操作 | 方法 |
| --- | --- |
| 按命名空间列出，以及按白名单列出 | `GET /k8s/cronjobs` |
| 读取，包括带点的名字 | `GET /k8s/cronjobs/{cluster}/{namespace}/{name}` |
| 修改 schedule、timeZone、并发策略、历史限制 | `PUT` 同一路径 |
| 暂停、恢复 | `POST .../suspend`、`POST .../resume` |
| 按模板创建一个 Job | `POST .../trigger` |
| 拒绝 Quartz、`TZ=` / `CRON_TZ=`、非法分钟、非法时区、非法并发、超范围历史限制 | `PUT` 返回 400，对象不变 |
| 白名单外的命名空间 | 400 |
| 不存在的 CronJob | 404 |
| VIEWER 调用暂停 | 403，对象不变 |
| 把 token 写进集群连接 | 400 |

触发出来的 Job 会带 `cronjob.kubernetes.io/instantiate=manual`，ownerReference 指向原 CronJob。Kubernetes 1.37 的 CronJob 控制器不会把这种手工 Job 写进 `status.active`，而是记一条 `UnexpectedJob`。测试等到这条事件，并等到 Job 控制器按模板拉起 Pod。权限用的是 chart 里同一组动词：`cronjobs` 的 get/list/update，`jobs` 的 create。ServiceAccount 不能列出白名单外的命名空间。

开启了 `OwnerReferencesPermissionEnforcement` 的集群会额外要求对 CronJob 有 delete 才能写 ownerReference。默认的 kube-apiserver 和 kind 不打开这个插件，chart 因此不授予 delete。

`POST /k8s/cronjobs` 和 `DELETE` 一个 CronJob 不是这个 API。测试如果看到 200 或 201/204 会失败。

## 怎么跑

需要 Docker，并且当前用户能访问守护进程。脚本只创建名为 `roundjob-cronjob-it` 的 kind 集群，kubeconfig 写到临时文件，API Server 必须是 127.0.0.1、localhost 或 `::1`。它不读取环境里原有的 `KUBECONFIG`，退出时删除这个集群。

```bash
bash scripts/k8s-cronjob-it.sh
```

kind 不在 `PATH` 上时，脚本会把 v0.33.0 下载到 `.cache/`（已 gitignore）。已安装的 `kind` 优先。`KIND` 可以指向别的二进制。

`go test ./...` 不会启动集群。只带 integration tag、但没设置 `ROUNDJOB_K8S_IT_KUBECONFIG` 时，测试跳过：

```bash
go test -tags integration ./test/k8scron/
```

自己准备集群时，也只能把 kubeconfig 指到本机 API，再设置 `ROUNDJOB_K8S_IT_KUBECONFIG`。指向其他地址会直接失败，不会发请求。

## 和 Kubernetes 1.29+ 对齐的地方

- schedule 用 API server 的标准 cron 解析器：5 段，或 `@yearly` `@annually` `@monthly` `@weekly` `@daily` `@midnight` `@hourly` `@every <duration>`。不是带秒的 Quartz。
- schedule 里不能再写 `TZ=` 或 `CRON_TZ=`。时区放在 `spec.timeZone`，例如 `UTC`。`Local` 会被拒绝。
- Helm 以前只有 ServiceAccount，没有 batch 权限。现在按 `ROUNDJOB_K8S_NAMESPACE_ALLOWLIST` 建 RoleBinding；名单里有 `*` 时改为 ClusterRoleBinding。名单里的命名空间必须已经存在。空名单不建绑定，进程也会拒绝调用。
- 不授予 CronJob 或 Job 的 delete。

## English

```bash
bash scripts/k8s-cronjob-it.sh
```

The script creates kind cluster `roundjob-cronjob-it`, points the test at that loopback kubeconfig, and deletes the cluster on exit. It does not read an existing `KUBECONFIG`. `go test ./...` does not start a cluster. Details of the HTTP coverage are in the table above.
