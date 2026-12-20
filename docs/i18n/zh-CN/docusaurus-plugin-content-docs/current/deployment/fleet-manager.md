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
- 要安装的版本所对应的已发布 `dcctl`。

## 安装 {#install}

安装前请[验证发布版本](./verifying-releases.md#script)。已发布的 `dcctl` 内置舰队管理器 chart，
并使用该版本的摘要固定 operator 镜像。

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

如果从源代码构建了 `dcctl`，请将 `TAG` 设为 operator 镜像标签，将 `OPERATOR_DIGEST` 设为
该镜像已验证的 `sha256:...` 摘要。请使用与该版本匹配的 `dcctl` 构建。

```bash
dcctl fleet-manager install --kube-context <management-context> \
  --image-tag "$TAG" --image-digest "$OPERATOR_DIGEST"
```

## 检查 {#verify}

```bash
kubectl --context <management-context> get fleetmanager cluster
kubectl --context <management-context> -n dc-fleet get deployment devicechain-fleet-manager
```

舰队管理器每次观察到 `FleetManager` 记录时都会写一行日志。

## 再次运行 {#rerun}

要升级仅观察安装，请使用目标版本的 `dcctl` 二进制文件运行 `dcctl fleet-manager install`，并沿用原来的上下文和命名空间。`dcctl fleet-manager install` 会拒绝启用了 `provider.enabled` 的部署。对于在 v1.18 中通过 Helm Chart 启用的提供方，请运行 `helm upgrade` 并再次传入提供方的 values 文件，其中应包含 `provider.enabled: true` 和目标版本的提供方镜像摘要。请先按 [v2.0 升级说明](./releases-and-upgrades.md)，在提供方的数据库 Secret 中加入 `ca.crt`；该 Secret 的 `dsn` 需要使用 `sslmode=verify-full`，且主机名须与服务器证书匹配。在此预览版中，暂不支持升级通过 `dcctl fleet-manager provider install` 安装的提供方。

`dcctl fleet-manager install` 会在进行任何更改前拒绝以下情况：

- 不属于 `devicechain-fleet` Helm release 的 `FleetManager`；
- 安装在另一个命名空间中的舰队管理器（传入该 `--namespace`，或先将其卸载）；
- 仍有操作在进行或已中断的 release；
- 回退到比已安装版本更旧的版本；
- 本版本无法使用的现有 `fleetmanagers.core.devicechain.io` 定义。

一个集群上只能运行一个舰队管理器。

## 提供方控制台状态 {#provider-console}

v2.0 不提供提供方控制台。请使用[设备群管理器观察器](#install)进行观察，并依次使用 `dcctl install` 和 `dcctl bootstrap` 创建实例。

## 卸载 {#uninstall}

```bash
dcctl fleet-manager uninstall --kube-context <management-context> --yes
```

这会删除 `FleetManager` 记录、Deployment、它的 ServiceAccount 和权限。CustomResourceDefinition 和命名空间
会保留。如果该命名空间中没有 release，它什么也不做并成功结束。
