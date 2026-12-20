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

要升级仅运行观察器的安装，请使用目标版本的 `dcctl` 运行 `dcctl fleet-manager install`，
并使用安装时的上下文和命名空间。
对于在 v1.18 中通过 Helm Chart 启用的提供方，请运行 `helm upgrade` 并再次传入提供方的 values 文件，
其中应包含 `provider.enabled: true` 和目标版本的提供方镜像摘要。请先按 v2.0 升级说明，
在提供方的数据库 Secret 中加入 `ca.crt`；该 Secret 的 `dsn` 需要使用 `sslmode=verify-full`，且主机名须与服务器证书匹配。

对于通过 dcctl 安装的控制台，请使用目标版本的 [provider upgrade](../reference/dcctl.md#dcctl-fleet-manager-provider-upgrade)。
请同时备份两个数据库，准备好操作员 Secret、`PGSSLROOTCERT`、原有计划、托管文件和信任文件。
操作期间禁止其他进程修改该安装。选择新的请求 ID。若已配置外部登录，还要传入原有的
`--external-ca` 和 `--external-pins` 文件。

```sh
dcctl fleet-manager provider upgrade --kube-context management --namespace dc-fleet \
  --plan provider.json --request maintenance-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt
```

升级期间登录会暂停。dcctl 关闭两条路由，分别以数据库所有者的身份先迁移身份库，再迁移 Fleet 库，
并检查迁移记录和运行时权限。它会等待私有工作负载就绪，逐一验证所有端点，然后先发布签发方，再发布控制台。
观察器继续运行，清单更新可能延迟。受管实例保持不变。

可以协调同一版本。升级到后续补丁版本或下一个次版本时，目标版本必须已验证该版本组合。
v2.0.0 没有符合条件的更早版本。dcctl 会在写入前拒绝未知构建、降级和跳过次版本的升级。
退出码 0 表示已通过网关 HTTPS 验证并完成操作。若操作中断或退出码为 1，请检查操作记录和路由，
使用**相同的请求 ID 和输入**重试。若路由 UID 无法确认，请从外部阻止流量，并通过 API 审计日志核实归属。
切勿强制回滚或删除待处理的 Helm 修订版。

`dcctl fleet-manager install` 会在进行任何更改前拒绝以下情况：

- 不属于 `devicechain-fleet` Helm release 的 `FleetManager`；
- 安装在另一个命名空间中的舰队管理器（传入该 `--namespace`，或先将其卸载）；
- 仍有操作在进行或已中断的 release；
- 回退到比已安装版本更旧的版本；
- 本版本无法使用的现有 `fleetmanagers.core.devicechain.io` 定义。

一个集群上只能运行一个舰队管理器。

## 发布提供商控制台 {#provider-console}

浏览器登录是可选功能。先安装观察者，然后
[准备两个提供商数据库和输入 Secret](./fleet-provider-databases.md)。
使用与已安装观察者对应的正式发行版二进制文件运行
[`dcctl fleet-manager provider install`](../reference/dcctl.md#dcctl-fleet-manager-provider-install)。

在观察者的命名空间中配置处于 Programmed 状态的 `fleet-login-gateway`。
使用计划中的准确主机名和端口，避免其他路由使用这些地址。

- `fleet-console` 使用 TLS 透传，接受 v1 TLSRoute。
- `fleet-issuer` 使用 `fleet-identity-tls` 终止 HTTPS，接受 v1 HTTPRoute。
  为 Gateway 的命名空间和 Pod 添加标签 `devicechain.io/fleet-login-gateway=true`。
  为整个 `devicechain-fleet-identity` Service 配置已获接受的 v1 BackendTLSPolicy。
  使用签发方主机名进行验证，并引用一个不可变的 ConfigMap，其中的 `ca.crt` 须与 `--builtin-ca` 匹配。

去掉 `--dry-run` 后运行同一安装命令，准备数据库并以私有方式部署工作负载。
随后命令会停止，并返回退出状态码 20。
分别完成 `provider enroll` 和 `provider finalize`。使用相同的计划、请求和密钥托管文件重复安装。
安装程序确认各端点和 Gateway HTTPS 可用后，会显示登录地址。

如果使用外部身份提供商，请将控制台的完整源地址加上 `/auth/callback/external`
注册为回调地址。启动时无法验证远端注册信息。请先实际测试外部登录，再投入使用。
如果外部身份提供商拒绝客户端，请根据登录页显示的错误代码检查客户端 ID 和重定向 URI。

## 卸载 {#uninstall}

```bash
dcctl fleet-manager uninstall --kube-context <management-context> --yes
```

这会删除 `FleetManager` 记录、Deployment、它的 ServiceAccount 和权限。CustomResourceDefinition 和命名空间
会保留。如果该命名空间中没有 release，它什么也不做并成功结束。
