---
title: 舰队管理器
---

# 舰队管理器 {#fleet-manager}

舰队管理器运行在一个**管理集群**上，与运行 DeviceChain 实例的集群分开。在本版本中它**只做观察**：
它记录集群上存在一个舰队管理器，并运行一个观察该记录的观察者。它不持有任何凭据，不写入任何内容，
也不会创建、更改或删除任何实例。注册实例集群以及在其上执行操作将在后续版本中提供。

[版本策略](./versioning-policy.md#compatibility-surfaces)涵盖观察者、其 chart 的配置值，以及
`dcctl fleet-manager install` 和 `uninstall` 命令。可选的舰队提供方及其设置和命令仍处于预览阶段。

## 安装的内容 {#what-is-installed}

`dcctl fleet-manager install` 将 `dcctl` 内置的 Helm chart `devicechain-fleet` 安装为 Helm release
`devicechain-fleet`：

| 对象 | 名称 | 说明 |
| --- | --- | --- |
| CustomResourceDefinition | `fleetmanagers.core.devicechain.io` | 只安装一次。release 从不更改或删除它。 |
| FleetManager | `cluster` | 集群中唯一的记录。`spec.namespace` 是 release 所在的命名空间，之后不能更改。 |
| ServiceAccount | `devicechain-fleet-manager` | 仅供该 Deployment 使用。 |
| ClusterRole 和 ClusterRoleBinding | `devicechain-fleet-manager` | 对 `fleetmanagers` 的 `get`、`list` 和 `watch`。没有其他权限。 |
| Deployment | `devicechain-fleet-manager` | 该版本 `operator` 镜像的一个副本，以 `--fleet-manager` 运行。 |

没有 Service、ingress 或指标端点。Pod 以非 root 用户运行，根文件系统只读，且不添加任何 capability。
Pod 就绪只表示观察者正在运行，并不能证明任何舰队操作已成功。

这些都不会影响实例集群。`dcctl install` 在实例集群上安装的 operator 既不安装 `FleetManager` 类型，
也不启用舰队管理器模式。

## 前提条件 {#prerequisites}

- 一个用作管理集群的 Kubernetes 集群，以及它的 kube-context。
- 在该集群上创建命名空间、CustomResourceDefinition、ClusterRole 和 ClusterRoleBinding 的权限。
- 已发布的 `dcctl`，或支持 OCI 的 Helm（用于直接安装 chart）。`dcctl` 按摘要安装自身版本的 operator 镜像。

## 安装 {#install}

```bash
dcctl fleet-manager install --kube-context <management-context>
```

`--kube-context` 是必需的：该命令从不回退到当前上下文。除非传入 `--namespace`，release 及其工作负载
安装在 `dc-fleet` 命名空间中。要在不做任何更改的情况下查看将安装的内容，请加上 `--dry-run`。

| 标志 | 含义 |
| --- | --- |
| `--kube-context` | 管理集群的 kube-context。必需。 |
| `--namespace` | release 及其工作负载所在的命名空间。默认 `dc-fleet`。 |
| `--registry` | 从镜像仓库的镜像站拉取 operator 镜像。tag 和 digest 仍为本版本的值。 |
| `--image-tag`、`--image-digest` | 安装另一个 operator 镜像以代替本版本的镜像，用于 `dcctl` 的开发构建。 |
| `--dry-run` | 检查集群并渲染 release，不做任何更改。 |

从 v1.18 起，发布流程会将舰队管理器 chart 发布到
`oci://ghcr.io/devicechain-io/charts/devicechain-fleet`。安装前请[验证发布版本](./verifying-releases.md#script)。
将 `TAG` 设为已验证的发布标签（例如 `v1.18.0`），将 `FLEET_CHART_DIGEST` 和
`OPERATOR_DIGEST` 分别设为 `charts/devicechain-fleet` 和 `operator` 已验证的 `sha256:...` 摘要。

```bash
helm install devicechain-fleet "oci://ghcr.io/devicechain-io/charts/devicechain-fleet@$FLEET_CHART_DIGEST" \
  --kube-context <management-context> --namespace dc-fleet --create-namespace \
  --set-string "image.tag=$TAG" --set-string "image.digest=$OPERATOR_DIGEST"
```

如果从同一版本的源代码安装，请将 chart 路径改为 `deploy/helm/devicechain-fleet`，并使用相同的镜像设置。

## 检查 {#verify}

```bash
kubectl --context <management-context> get fleetmanager cluster
kubectl --context <management-context> -n dc-fleet get deployment devicechain-fleet-manager
```

舰队管理器每次观察到 `FleetManager` 记录时都会写一行日志。

## 再次运行 {#rerun}

对于仅运行观察器的安装，请再次运行 `dcctl fleet-manager install` 来升级同一个 release。
如果 release 启用了提供方，请运行 `helm upgrade` 并再次传入提供方的 values 文件，其中应包含
`provider.enabled: true` 和目标版本的提供方镜像摘要。

`dcctl fleet-manager install` 会在进行任何更改前拒绝以下情况：

- 不属于 `devicechain-fleet` Helm release 的 `FleetManager`；
- 安装在另一个命名空间中的舰队管理器（传入该 `--namespace`，或先将其卸载）；
- 仍有操作在进行或已中断的 release；
- 回退到比已安装版本更旧的版本；
- 本版本无法使用的现有 `fleetmanagers.core.devicechain.io` 定义。

一个集群上只能运行一个舰队管理器。

## 发布提供商控制台 {#provider-console}

浏览器登录是可选功能。请使用 Helm 部署提供商服务。准备好专用身份服务、已注册的客户端、
信任和会话 Secret 以及已签名前端镜像的摘要。配置期间必须能访问签发方。
在发布所在的命名空间中，为 Gateway `fleet-login-gateway` 配置名为 `fleet-console`
的 TLS 透传监听器。请勿通过其他路由发布控制台域名。

1. 在 `provider.console` 中设置 `origin`、`clientId` 和 `frontendDigest`，将
   `replicasReady` 保持为 `false`。等待身份服务和提供商服务完成滚动更新。
   确认提供商服务的每个副本都对匿名请求 `GET /auth/session` 返回 HTTP 204。
2. 在第二次升级时将 `provider.console.replicasReady` 设为 `true`，发布 TLSRoute。
   确认 Gateway 已接受该路由，然后登录。

如果使用外部身份提供商，请将控制台的完整源地址加上 `/auth/callback/external`
注册为回调地址。启动时无法验证远端注册信息。请先实际测试外部登录，再投入使用。
如果外部身份提供商拒绝客户端，请根据登录页显示的错误代码检查客户端 ID 和重定向 URI。

## 卸载 {#uninstall}

```bash
dcctl fleet-manager uninstall --kube-context <management-context> --yes
```

这会删除 `FleetManager` 记录、Deployment、它的 ServiceAccount 和权限。CustomResourceDefinition 和命名空间
会保留。如果该命名空间中没有 release，它什么也不做并成功结束。
