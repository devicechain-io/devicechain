---
title: 舰队管理器
---

# 舰队管理器 {#fleet-manager}

舰队管理器运行在一个**管理集群**上，与运行 DeviceChain 实例的集群分开。在本版本中它**只做观察**：
它记录集群上存在一个舰队管理器，并运行一个观察该记录的观察者。它不持有任何凭据，不写入任何内容，
也不会创建、更改或删除任何实例。

更改实例需要另外的预览功能组件，本次安装不会启用它们。你可以用[集群内执行器](./kubernetes-operator.md#in-cluster-executor)
注册实例集群。之后，在实例所有者允许后，可选的舰队提供方的控制台可以
[升级实例或更改其功能领域](./kubernetes-operator.md#provider-changes)。提供方不能创建实例。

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
并检查迁移记录和运行时权限。
它会等待私有工作负载就绪，逐一验证所有端点，然后先发布签发方，再发布控制台。
观察器继续运行，清单更新可能延迟。受管实例保持不变。

可以协调同一版本。升级到后续补丁版本或下一个次版本时，目标版本必须已验证该版本组合。
**v2.3.0 仅接受从 v2.2.0 升级。** 升级前，两个数据库的迁移记录和运行时权限都必须与 v2.2.0 完全一致。
如果你使用的是更早的版本，请先逐个次版本升级到 v2.2.0，每一步都使用对应版本的 dcctl。
dcctl 会在写入前拒绝未知构建、降级和跳过次版本的升级。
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

## 卸载和重新连接提供商 {#provider-uninstall}

升级后，请仅使用新版 dcctl 管理提供商控制台。

如果你用 dcctl 安装了提供商，请使用与提供商当前安装版本匹配的 dcctl。通过 Helm 安装的 v1.18 提供商请[继续使用 Helm](#rerun)。暂停自动化和其他写入操作。使用原计划、密钥托管文件和信任文件。配置了外部登录时，还要提供 `--external-ca` 和 `--external-pins`。允许删除归属已确认的 chart 资源和两条路由，并读取所有 Pod、ReplicaSet 和消息代理的 PVC。还需允许列出命名空间中的 BackendTLSPolicy 对象，并读取策略引用的签发方 CA ConfigMap。

```sh
dcctl fleet-manager provider uninstall --kube-context management --namespace dc-fleet \
  --plan provider.json --request remove-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt
```

dcctl 撤下两条路由，验证网关已关闭访问，移除提供商工作负载，并确认控制器、Pod、Service、网络策略、ServiceAccount 和消息代理配置均已移除。观察者继续运行。命令列出保留的命名空间、Helm 历史、身份和 Fleet 数据库、消息代理 PVC、密钥托管文件、生成的 Secret 和两份归属记录。存在提供商状态时，普通观察者卸载命令会拒绝执行。如果卸载中断，请保持流量阻断，使用原上下文、命名空间、计划和请求重试。撤下任一路由前，dcctl 会核对两条路由的 UID，并确认操作员 Secret、TLS Secret、生成的 Secret、Helm 修订版 Secret、消息代理 PVC 和两份归属 ConfigMap 均无所有者引用。请先解决冲突再重试。

重新连接同一身份域时，沿用原计划和文件，使用新请求并省略注册密码，使用 `--dry-run` 时同样省略。每个请求只能使用一次：dcctl 会拒绝任何已执行过的请求，包括之前的卸载或重新连接请求。dcctl 验证保留的状态，在私有环境部署并检查各端点后再发布。每次重新连接都使用新的浏览器密钥和原消息代理卷上的新会话目录。请先检查剩余空间。用户需要重新登录。

通过 dcctl 升级后，请等待控制台重新发布，然后使用与已安装版本匹配的 dcctl。如果升级中断，请用原请求完成升级。有任何轮换记录（包括已中止的轮换）时，dcctl 会拒绝卸载和重新连接。重新连接或离线恢复后仍无法升级或轮换。

保持旧版 dcctl 自动化任务处于停止状态。从卸载的首次写入到重新连接完成，Helm 始终显示 `pending-upgrade`，包括仅运行观察者的阶段。这会阻止在此期间用 v1.18 启动的卸载，但无法阻止已经通过状态检查的卸载。请保留该修订版。

`v3/` 校验值涵盖不可变 Secret 的 UID 和数据。仅更改元数据不会重启 Pod。如果回执或校验值为旧格式，请从外部阻断流量，并根据审计记录核对路由 UID 和所有者引用后再手动移除。

如果路由创建请求未收到确认，即使名称、标签和配置一致，也不能证明归属。只要该路由仍存在，dcctl 就不会删除任何一条路由。请从外部阻断流量，在 Kubernetes API 审计日志中核对创建时的 UID 后再手动删除路由，然后完成中断的请求。

对已发布的控制台再次运行 `provider install` 时，dcctl 会重新检查。如果读取到与发布记录相矛盾的内容，例如未经验证的 Pod 或端点、错误的 BackendTLSPolicy 或其他签名密钥，dcctl 会关闭归其所有的路由。请排除原因后重新运行安装。如果因连接中断、超时、对象无法读取或数据库无响应而无法完成检查，两条路由会保持开放，dcctl 会报告原因。此时控制台处于未验证状态。请重复安装直到检查通过，或卸载提供方。dcctl 在获取集群租约之前会检查托管文件、状态记录、Secret 和数据库。在此阶段发现的故障不会改变路由，即使纳管隔离已失效也是如此。请使用 `provider uninstall` 关闭路由。

关闭路由需要访问 API 服务器并持有集群租约。如果 dcctl 报告无法关闭路由，或者卸载自身的检查也失败，请在网关前面的负载均衡器、防火墙或 DNS 上阻断两个主机名。将 HTTPRoute `devicechain-fleet-issuer` 和 TLSRoute `devicechain-fleet-console` 的 UID 与 `fleet-provider-lifecycle` 或 API 审计日志核对，仅删除 UID 一致的路由。然后排除原因，并重复同一个卸载请求。

```sh
dcctl fleet-manager provider install --kube-context management --namespace dc-fleet \
  --plan provider.json --request attach-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt
```

### 手动退役

1. 完成提供商卸载。验证[配对备份](./fleet-provider-databases.md#backup-and-restore)，保存计划、Helm 修订号和 `fleet-provider-lifecycle` 中的对象 UID。归属证据缺失或冲突时停止操作。删除时使用 UID 和资源版本作为前置条件。
2. 由数据库管理员仅清理归属已核实的提供商模式、授权和标记。此操作会清除账户、密钥、项目历史和权限。保留客户数据库和登录角色。
3. 删除已核实的 PVC 会停用会话存储。请先与存储管理员确认后端卷、回收策略和快照。删除列出的生成 Secret 会清除工作负载凭据、信任配置、浏览器密钥和安装种子。
4. 命名空间内最后移除预留和生命周期 ConfigMap，这将结束归属跟踪和断点续作。保留观察者，除非另行退役已核实的版本和历史。保留网关、证书、输入 Secret、共享 CRD 和无关对象。加密备份不再需要托管文件后，按保留策略单独处理该文件。

## 卸载 {#uninstall}

```bash
dcctl fleet-manager uninstall --kube-context <management-context> --yes
```

这会删除 `FleetManager` 记录、Deployment、它的 ServiceAccount 和权限。CustomResourceDefinition 和命名空间
会保留。如果该命名空间中没有 release，它什么也不做并成功结束。
