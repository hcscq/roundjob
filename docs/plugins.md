# RoundJob 插件与自定义发行版开发指南

RoundJob 采用类似 Caddy / PocketBase 的**编译期可插拔架构**。外部项目无需 Fork 源码，只需创建独立 Go 模块引用 `github.com/roundjob/roundjob`，即可将自定义任务执行器、自定义身份认证、自定义业务表迁移与自定义 React 控制台页面打包为 **1 个单一可执行文件**。

完整可运行示例见仓库内的 [examples/custom-distro](../examples/custom-distro/main.go)。

---

## 1. Go 插件接口体系（`pkg/plugin`）

所有插件必须实现基础身份契约：

```go
type Plugin interface {
    ID() string
    Name() string
    Version() string
    Description() string
}
```

按需组合以下正交可选接口：

| 接口 | 用途 |
| --- | --- |
| `Lifecycle` | `Start(ctx, Runtime)` / `Stop(ctx)` 生命周期；可通过 `Runtime.ProvideService` 与 `plugin.LookupService[T]` 共享类型化服务 |
| `DependencyProvider` | 声明 `DependsOn() []string`，由核心按拓扑序启动、逆序停机（检测循环依赖） |
| `MigrationProvider` | 申报插件自有 PG DDL（建议使用 `p_{pluginId}_*` 表前缀），由核心在 `pg_advisory_lock` 下按 `plugin:{id}:{version}` 幂等记录 |
| `RouteProvider` | 挂载 `/api/plugins/{id}/*`（自动复用核心认证、CORS、CSRF）、`/api/plugins/{id}/public/*` 或顶层自定义协议前缀 `CustomRoot`；支持 `RequirePerm` 与 `RequireAction` 动态资源鉴权 |
| `ExecutorProvider` | 注册自定义 `executor_type` 实现 `ResolveTargets(ctx, TargetRequest)`、`Beat`、`Dispatch`、`Kill`（含精确 `LogID`）、`FetchLog` |
| `LogStreamProvider` | 可选实时流接口 `StreamLog(ctx, LogRequest) (<-chan LogEvent, error)`，自动对接 `GET /api/logs/{id}/stream` SSE 接口 |
| `TaskCatalogProvider` | 声明任务 Handler 清单、能力标记（`supportsParams`/`supportsDryRun`/`supportsKill`/`supportsLogStream`/`scopeParamKey`）与 `ParamSchema`（SSOT） |
| `UIProvider` | 返回 `UIManifest`（菜单项与路由元信息），聚合暴露在 `GET /api/plugins/manifest` |

### 复⽤内置 WebSocket 通道（`plugins/wsagent` + `pkg/wsagent`）

若您的插件希望直接在已连入的内网/边缘 Agent 节点上发送自定义 RPC 或定向派发，只需实现 `DependencyProvider` 声明依赖 `"wsagent"`，并在 `Start` 中获取 `wsagent.Service`：

```go
func (p *MyPlugin) DependsOn() []string { return []string{wsagent.PluginID} }

func (p *MyPlugin) Start(_ context.Context, rt plugin.Runtime) error {
    svc, _ := plugin.LookupService[wsagent.Service](rt, wsagent.ServiceKey)
    // svc.SendRPC(ctx, nodeID, "my.rpc", payload)
    // svc.DispatchToNode / svc.KillOnNode / svc.OnHeartbeat / svc.OnRunFinished
    return nil
}
```

客户端侧可通过 `pkg/wsagent.Client` 注册自己的 `RegisterHandler` 与 `RegisterRPC`。

---

## 2. 自定义身份认证（`pkg/auth`）

实现 `pkg/auth.Provider` 即可接入自定义 SSO、企业目录或请求头认证：

- 标准有状态模式：回调时调用 `rt.Users.UpsertExternalUser` 自动建档（默认 `PENDING` 角色待管理员审批），并用 `rt.Sessions.SignToken` / `SetSessionCookies` 签发会话。
- 无状态令牌/代理模式：若您的外部凭证无需在核心 `users` 表中预先落库，请显式实现 `StatelessPrincipalProvider` 返回 `true`；核心中间件会严格校验证件与 `Provider.ID()` 的一致性，阻止跨源伪造。

---

## 3. 自定义前端页面（`@roundjob/console-shell` + `WithWebFS`）

1. 在您的前端工程中安装 `react`、`react-dom`、`antd` 与 `@ant-design/icons`（`@roundjob/console-shell` 将它们声明为 `peerDependencies`）。
2. 在入口 TSX 中装配 `<RoundJobApp extraPlugins={[...]} branding={...} />`，将后端 `UIProvider` 声明的 `componentId`（或路由路径）映射到您的 React 组件：

```tsx
<RoundJobApp
  branding={{ title: 'My Scheduler' }}
  extraPlugins={[
    {
      pluginId: 'my-plugin',
      routes: {
        'my.component': MyCustomPage,
      },
    },
  ]}
/>
```

3. 构建静态产物后，通过 `//go:embed all:dist` 生成 `fs.FS`，在 `app.New` 中传入 `app.WithWebFS(customWebFS)` 即可打包为一个独立的二进制文件。
