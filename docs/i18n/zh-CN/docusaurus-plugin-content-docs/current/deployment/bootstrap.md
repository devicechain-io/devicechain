---
sidebar_position: 1
title: 初始化实例
---

# 初始化实例 {#bootstrap-an-instance}

构建 DeviceChain 部署需要两个命令。`dcctl install` 一次性准备集群，随后 `dcctl bootstrap` 在其上启动完整实例，包括基础设施和全部服务工作负载；需要多少实例，就运行多少次：

```bash
dcctl install local
dcctl bootstrap local my-instance
```

`dcctl` 内嵌 OpenTofu 配置、Helm chart 和 Operator 清单。部署已发布的镜像无需检出源码或安装 `git`。使用 `--build` 时，请在检出的源码目录中运行命令。

`install` 和 `bootstrap` 会调用 `PATH` 中的 `kubectl` 和 `tofu`（或 `terraform`）。由 `dcctl` 管理 kind 集群时，还要安装 `docker` 和 `kind`。使用 `--build` 时，你需要 `docker` 和 `ko`。如果缺少 `ko`，预检只会发出警告，但构建会失败。详见[前置条件](#prerequisites)。

:::note 状态
`dcctl install local` 和 `dcctl bootstrap local` 已实现，并在本地 kind Kubernetes 上端到端验证。不存在 kind 集群时，install 会创建，除非指定 `--yes` 否则先确认。`gcp` 提供商是计划中的后续工作。
:::

## GKE 上的 broker 存储

当 GKE 的 SSD StorageClass 可用时，`dcctl bootstrap` 创建的新 GKE broker 使用 `premium-rwo`（`pd-ssd`）。JetStream 的同步磁盘写入使磁盘延迟尤为重要，使用 `--ha` 的三个副本时更是如此；SSD 可避免依赖小容量 balanced 磁盘的最低 IOPS。其他云和 kind 继续使用集群默认存储类。OpenTofu 实例输入 `nats_jetstream_storage_class`（模块输入 `jetstream_storage_class`）默认为 `""`，此时省略 `config.jetstream.fileStore.pvc.storageClassName`。如需其他存储类，请在首次 apply 前设置。

现有 PVC 的存储类及 StatefulSet 的卷声明模板不可变。升级时，以及 bootstrap 发现现有 broker 或 JetStream 卷声明时，`dcctl` 不设置此输入。模块通过 `lifecycle.ignore_changes` 保留首次选择（包括未设置的情况），后续默认值不会改变它。现有 GKE broker 保留当前磁盘；本次变更不会将数据迁移到 SSD。

## 安装集群 {#install}

`dcctl install <provider>` 准备承载实例的集群，安装所有实例共享的前置组件。

在 `dc-k8s-system` 中安装 **DeviceChain Operator** 和它协调的 `Instance`、`InstanceConfiguration` 两个自定义资源定义。集群只有具备它们才能承载实例：bootstrap 声明 `Instance`，资源定义不存在时不能声明。参见 [Operator](./kubernetes-operator.md)。

在 `dc-system` 中安装：

- 关系数据库 `dc-rdb`，每实例一个数据库；
- 保存数据库备份归档的对象存储。

另外各自使用独立命名空间安装：

- CloudNativePG Operator（`cnpg-system`），传入 `--no-cnpg` 时跳过；
- cert-manager（`cert-manager`）；
- 监控 Prometheus、Grafana（`monitoring`），见[可观测性](./observability.md)；
- ingress 控制器：Traefik，以及它所服务的 Gateway API 定义。`ingress-nginx` 已弃用，不再安装。已经运行它的集群会保留它并继续提供服务，同时在它旁边增加 Traefik，见[将现有安装迁移到 Traefik](./ingress-cutover.md)。

每集群一个 Operator，由全部实例共享。因此由集群命令安装，而非各实例分别安装；集群升级到新版本也从此处开始，参见[发布与升级](./releases-and-upgrades.md#rolling-upgrades)。

install 还创建基础数据库身份，用于创建各实例自己的数据库登录，并在集群记录安装结果。

目标集群选择：

- **`local`**：`--cluster <name>` 指定 kind 名，默认 `devicechain`。不存在则创建，未指定 `--yes` 时先确认；存在则复用。
- **现有集群**：`dcctl install local --kube-context <ctx>` 使用已有集群。`dcctl` 从不创建或删除通过此方式访问的集群。

如果希望在安装任何内容之前，先在屏幕上逐步完成检查、选择选项并审核计划，请运行 `dcctl install local --ui=tui`；参见[安装终端界面](./install-terminal-ui.md)。

### 重新运行安装 {#re-running-install}

在同一集群上重新运行 `install` 会重新应用 Operator 和集群前置组件。备份存储卷保留原有大小，参见[备份存储大小](#backup-store-size)。

只要集群上还有任何实例，**更改其设置**（`--ha`、`--compact`、监控、备份、`--backup-snapshot-class`、数据库放置）就会被拒绝。每个实例都是按照初始化时已有的设置构建的，设置改变时不会重建任何实例。异地归档也是如此：`--backup-credentials-file` 指向不同的端点或事件存储桶时同样会被拒绝，因为每个实例的事件存储会继续归档到构建时所用的那个目标。

实例运行期间，你可以[调整 WAL](#relational-store-wal)，也可以提高 `--max-connections`（参见[连接预算](#connection-budget)）。此时不能降低连接上限。重新运行时省略 `--max-connections` 会保留集群现有的预算。

**中途失败的运行也用同样的方式修复。** 排除原因后，再次运行同一条 `dcctl install`。如果备份对象存储第一次未能启动（例如无法拉取其镜像），重新运行会删除它、重新创建它并等待它就绪，与第一次运行完全相同。如果原因仍然存在，重新运行会以同样的方式失败。在报告集群已安装之前，`install` 还会检查备份对象存储是否已完成发布，因此早先失败的更改留下的未就绪存储会被报告出来，而不会被略过。

`install` 还会最多等待 15 分钟，直到关系数据库的每个实例都已加入；若仍有实例未加入，它会以错误退出，并指出该数据库及其已就绪的实例数。此时安装已经记录，集群锁也已释放，因此在它仍在等待时就可以初始化实例。要跟踪数据库，请用 `kubectl` 观察它；再次运行同一条 `dcctl install` 也会继续等待，但它会重新应用前置组件，并在运行期间拒绝初始化。

在安装、升级或恢复时，如果所有错误都是下载 chart 时的网络故障，`dcctl` 会重试应用操作。这种情况下最多尝试三次。如果等待仍处于首次尝试开始后的十分钟内，则分别等待 5 秒和 15 秒。每次重试前会重新检查集群身份和租约。如果无法连接 CloudNativePG 的准入 webhook，`dcctl` 会等待它恢复。恢复后会再尝试应用一次。如果安装仍失败，请重新运行相同的 `dcctl install` 命令继续。

### 安装状态存放位置 {#install-state}

前置组件通过 OpenTofu 应用，其状态保存在运行 `dcctl install` 的机器上，位于 `~/.devicechain/clusters/<cluster-uid>/infra`。

该目录以集群的身份（即其 `kube-system` 命名空间的 UID）而不是名称为键。被删除后重新创建的 kind 集群会沿用相同的 context 名称，却不包含旧状态所描述的任何资源。`infra/` 旁边的 `cluster.json` 记录了你所熟知的集群名称和 kube-context，便于你把目录与集群对应起来：

```bash
cat ~/.devicechain/clusters/*/cluster.json
kubectl --context <kube-context> get namespace kube-system -o jsonpath='{.metadata.uid}'
```

OpenTofu 提供程序被固定为精确版本，每次运行（包括 `dcctl destroy`）都会把该目录中的 `.terraform.lock.hcl` 移到此 dcctl 固定的版本上。因此每次运行都会向提供程序注册表查询有哪些版本，所以该注册表，或你配置的提供程序镜像，必须可以访问。

重新运行依赖这份状态，因此**已安装的集群只能从持有其目录的机器上重新安装**。从另一台机器对它运行 `dcctl install`，会在应用任何内容之前被拒绝：

```text
cluster ... is already installed (by dcctl <version>, <time>), but this machine holds no state
for it under ~/.devicechain/clusters/<cluster-uid>. It was installed from another machine, and
re-applying from empty state would try to create every prerequisite again. Run `dcctl install`
from the machine that installed it
```

从空状态应用会把每个前置组件都规划为新建，并在中途因名称已被占用而失败，因此拒绝才是安全的结果。但这也使该目录成为本页每一次重新运行（包括提高 `--max-connections`）的前提条件。

该目录是集群前置组件状态的唯一副本，任何 DeviceChain 备份都不包含它。请把它与执行安装的机器一起保管。如果要由另一台机器接手，请先把整个 `~/.devicechain/clusters/<cluster-uid>/` 目录复制过去。其中包含集群根的状态（包括凭据），因此请像对待托管目录那样对待它。

### TLS、标志与笔记本安装 {#install-tls-and-flags}

install 的 `--no-tls` 仅与 `--compact` 合用时有效，省略 cert-manager；没有 compact 时拒绝。单实例使用明文 HTTP，应对 bootstrap 指定该标志。

开启 TLS 时，实例的证书来自 chart 在实例命名空间中创建的自签名证书颁发机构，因此浏览器会警告一次。需要验证实例的客户端（例如通过 HTTPS 注册的设备）应信任该颁发机构，而不是跳过验证。它以 `ca.crt` 保存在证书自身的 Secret 中（除非改名，否则为 `devicechain-tls`）：

```bash
kubectl -n dci-<id> get secret devicechain-tls -o jsonpath='{.data.ca\.crt}' | base64 -d > instance-ca.pem
curl --cacert instance-ca.pem https://<host>/
```

该颁发机构有效期十年。主机证书续期不会改变它，且 chart 固定了其私钥（`rotationPolicy: Never`），因此即使颁发机构被重新签发，仍能验证旧机构签发的证书。只有删除该机构自身的 Secret（`devicechain-tls-ca`）才会创建新的机构，此时客户端需要重新获取 `ca.crt`。从旧版 chart 升级的实例会保留原有的自签名证书直到下次续期；删除 `devicechain-tls` Secret 可立即由该颁发机构重新签发。已迁移到 Gateway 的实例会一直使用 `devicechain-tls-gateway`，其中是同一机构签发的新叶子证书，因此请改从该 Secret 获取 `ca.crt`。

完整标志见[安装标志](#install-flags)。在笔记本上，请遵循[快速入门步骤](../quickstart/first-device.md#1-bring-up-an-instance)，包括其 [CPU、内存和 Windows shell 前提条件](../quickstart/first-device.md#prerequisites)。

集群 install 未完成时，bootstrap 拒绝并提示应运行的安装命令，upgrade 同样拒绝。

### 移除集群 {#removing-a-cluster}

目前还没有卸载前置组件的命令。[`dcctl destroy`](#destroy) 只移除一个实例，并保留前置组件。要移除由 `dcctl install` 创建的本地集群，请用 kind 删除它：

```bash
kind delete cluster --name devicechain
docker rm -f kind-registry   # the local image registry, if you used --build
```

kind 对 `~/.devicechain/clusters/` 一无所知，因此用这种方式删除集群会留下它的目录。之后对记录在该集群上的实例执行 `dcctl destroy` 时，只有在记录的 context 已不再响应的情况下，才会连同该实例自己的本地状态一起删除这个目录，参见[移除实例](#destroy)。你也可以在通过其 `cluster.json` 确认它属于哪个集群之后手动删除它。

对于你保留的集群，例如托管集群或任何不是由 `dcctl install` 创建的集群，最后一个实例被销毁后，前置组件仍会保留。不支持手动移除它们：其中包括共享的关系数据库及其备份、你使用的集群内备份对象存储，以及销毁时保留或未能移除的实例备份（参见[实例备份的处理](#destroy-backups)）。只要它们还在，就请保留 `~/.devicechain/clusters/<cluster-uid>/` 下的集群目录，因为之后在该集群上的每次 `dcctl install` 都依赖它（参见[安装状态存放位置](#install-state)）。

### 连接预算 {#connection-budget}

关系数据库有固定连接数，由 `--max-connections` 设置，默认 `700`。每个实例根据启用的领域，为实例的数据库账号和各领域的独立账号预留连接。预留超过剩余量时，bootstrap 拒绝。

`default` 配置档运行八个使用数据库的服务，因此一个 `default` 实例预留 339 个连接，`700` 可容纳两个。以较早默认值（`600`）安装的集群在重跑时保留原预算，所以第二个 `default` 实例，或使实例预留增加的升级，可能被拒绝：请先重新运行安装该集群时使用的 `dcctl install` 并加上 `--max-connections 700`（例如 `dcctl install local --max-connections 700`）来提高预算。

检查在**写入任何实例内容之前**执行，不创建命名空间、数据库或登录，因此被拒绝后无需清理。承载多个实例或大量领域的集群需更大预算。

默认情况下，每个服务可保留整个连接池的空闲连接。连接池大小默认为 20，可用 `maxOpenConnections` 调整。调低 `maxIdleConnections` 可以减少保留的空闲连接。连接打开一小时后，连接池会关闭空闲连接，正在使用的连接则在归还时关闭。预留覆盖每领域一个满池 Pod，加发布期间一个额外 Pod，因此默认池都容纳得下。通过 `--values` 设置的 `replicas` 或更大的 `maxOpenConnections` 会计入预留（包括发布期间的额外 Pod），因此上面的预算检查已经覆盖它们。以其他方式做出的同样更改不会被计入，忙碌期可能持有比预留更多的连接，应核对实例连接上限。

实例运行期间，你可以[调整 WAL](#relational-store-wal)，也可以提高连接预算。要提高预算，请重新运行 `dcctl install`，为 `--max-connections` 指定更大的值。这并非没有代价：更改数据库连接上限会逐个重启数据库实例。没有 `--ha` 时只有一个数据库实例，因此重启期间**集群所有实例短暂失去数据库**，应在低峰执行。

`dcctl upgrade` 也受同一预算约束。新版本可能改变实例关系型领域的连接需求，因此升级会在写入任何内容前检查实例数据库账号和各领域独立账号的连接上限。现有上限足够时，无需重新核算预算；预算无法容纳增长时，升级拒绝执行且不改变任何内容：

```text
this release needs instance "my-instance"'s database login to hold <n> connections, up from <m>,
and nothing has been changed: ... Destroy an instance, or raise the budget by re-running
`dcctl install` with a larger --max-connections
```

解决办法如上，会重启数据库。预算接近耗尽的集群应在升级窗口**之前**的低峰提高预算，避免升级时才发现不足。

可容纳的增长在服务滚动更新前应用。新版本需要的连接**减少**时，只有所有服务都在新版本上就绪后才降低登录上限。降低失败不会使升级失败，因为服务已经运行；它会打印以 ``re-run `dcctl upgrade` to finish it`` 结尾的警告。完成前，登录占用的预算仍高于所需。`dcctl upgrade --dry-run` 报告将执行的检查，不登录存储。

## 初始化过程 {#what-it-does}

初始化按顺序构建实例。失败时会指出具体步骤。

`dcctl bootstrap` 创建实例时会生成数据库密码、代理的证书颁发机构和登录凭据、跨服务密钥和密钥存储根密钥等凭据。对运行中的实例执行常规初始化时，命令会在第 3 步停止，此时尚未改动基础设施或 Helm chart。要更新运行中的实例，请使用 `dcctl upgrade`，详见[版本与升级](./releases-and-upgrades.md#rolling-upgrades)。

中途**失败**的初始化不同，修复方法仍是重跑。第 3 步只拒绝**运行中**实例：第 8 步写入的配置文档存在，且首次初始化已完成。第 5 步声明实例时，会记录首次初始化尚未完成，只有成功结束的运行才删除此记录。因此任何步骤失败，包括 Helm 安装或等待就绪，都留下一个未完成实例；在同一台机器上重跑相同的 `dcctl bootstrap` 命令即可完成。

由早期 `dcctl` 版本开始初始化的实例没有此记录。如果在第 8 步开始后失败，第 3 步无法将它与运行实例区分，会拒绝执行，并给出两种继续方式：用 `dcctl upgrade` 执行相同的 Helm 安装和就绪等待，或用 `dcctl destroy` 删除后重新初始化。

:::warning 一次性例外：数据库迁移至 CloudNativePG 之前创建的实例
关系型数据库已从 StatefulSet 改为 CloudNativePG 集群，无法原地升级。对更早创建的实例，初始化会**拒绝**执行，并说明如何导出数据或有意丢弃数据。详见[旧数据库例外](#legacy-db-removal)。
:::

### 关系型存储 WAL 调优 {#relational-store-wal}

`dcctl install --relational-store-max-wal-mib 4096` 将共享关系型存储的 `max_wal_size` 软检查点目标设为 4096 MiB。省略此标志会保留已记录的选择；首次安装且未选择时，沿用根配置的 PostgreSQL 默认值（1 GiB）。传入 `--relational-store-max-wal-mib=0` 会记录恢复默认值的选择。正数必须至少为 64 MiB。选择在应用前记录，因此应用失败后不带标志重试仍会保留该选择，包括显式恢复默认值。

这是软检查点目标，并非 `pg_wal` 的硬上限：检查点或归档落后时 WAL 可以超过它。集群根配置仍会拒绝超过关系型存储容量四分之一的目标。性能规格推荐 WAL 值，但不会自动应用。此更改只需重新加载，集群中存在实例时也允许更改。

### 旧数据库例外 {#legacy-db-removal}

Operator 无法接管 StatefulSet 的数据目录，因此不支持原地升级。拒绝执行可防止旧数据库被删除后，一个空数据库接管相同主机名，导致实例看似健康却没有数据。

`--allow-legacy-db-removal` 可跳过此处和第 3 步的检查。第 3 步也允许你用 `--restore-tsdb-from` 或 `--restore-root-key` 重试恢复。事件存储只在创建时才会从备份恢复。如果实例已有根密钥，你从托管文件恢复的密钥必须与它一致。

标志按数据库归属拆分：关系型数据库属于集群，由 `dcctl install --allow-legacy-db-removal` 处理；事件存储属于实例，由 `dcctl bootstrap --allow-legacy-db-removal` 处理。

### 一个集群上的多个实例 {#several-instances}

同一集群可承载多个 DeviceChain 实例。每个实例的服务、代理（NATS）、事件存储（TimescaleDB）和凭据都在独立命名空间中。名称为实例名加 `dci-` 前缀，例如 `devicechain` 实例位于 `dci-devicechain`。

此前缀避免实例命名空间与集群使用的命名空间冲突。实例 ID 无法占用 `monitoring`、`cert-manager`、`traefik` 等名称。

每个实例使用独立登录连接共享关系型数据库，该登录仅拥有一个数据库，因此无法访问其他实例的数据。

共享的是集群前置组件：DeviceChain Operator 及其自定义资源定义、Ingress 控制器、cert-manager、CloudNativePG Operator、监控、关系型数据库和备份对象存储。[`dcctl install`](#install) 只安装一次。每次初始化都复用它们，并遵循集群安装时的高可用、紧凑配置、监控及备份设置。

集群中以下两项只能属于一个实例，初始化会处理冲突：

- **Ingress 主机名。** 两个实例使用同一主机名时，Ingress 控制器会静默地只服务一个。主机名已被其他实例使用时初始化拒绝执行。为每个实例设置独立 `--host`，本地集群例如 `--host beta.localhost`。
- **本地 MQTT 端口。** 本地集群中，机器的 1883 端口连接第一个实例的代理，1884 和 1885 分别连接第二个和第三个实例的代理：每个新的本地实例会分配到三者中第一个空闲的端口。在这两个额外端口发布之前创建的集群只有 1883。更多实例的代理可从集群内部访问，初始化会对此提示。

#### Ingress 与自带控制器 {#ingress-controller}

集群安装会部署一个 Ingress 控制器，每个实例的路由由 Chart 提供。边缘不承担任何安全控制：服务令牌签发端点（共享密钥和区域绑定两种）和签名密钥集由 `user-management` 在一个没有任何 Ingress 路由指向的内部端口上提供，因此无论使用哪种控制器，公开端口对它们都返回 404。共享密钥签发端点由共享的服务密钥保护，该密钥以恒定时间比较；区域绑定签发端点由调用区域自己挂载的凭据保护。Chart 的路由不带任何配置 snippet。在保留 `ingress-nginx` 的集群上，`dcctl install` 会关闭配置片段，并恢复控制器默认的注解风险级别。只要该控制器类的任何 Ingress 带有 `*-snippet` 注解，它就会先拒绝继续，并列出每一项：请使用 `dcctl upgrade` 升级所属实例，或移除该注解，然后重新运行 `dcctl install`。参见 [v1.6.0 升级说明](/1.6/deployment/releases-and-upgrades#v160-nginx-snippets-off)。

如果你自带控制器，它必须实现 Gateway API，并提供 Chart 渲染出的 Gateway 和 HTTPRoute（`ingress.controller: gateway`，也是唯一的取值；Chart 的 README 列出了这类控制器必须做到的事）：

- 将 `/api/<area>` 路由到相应功能区 Service 的 `graphql` 端口并去掉前缀。`sparkplug-ingest` 和 `lwm2m-ingest` 没有公开 API，请跳过这两个功能区。
- 将 `/` 路由到控制台。
- 启用相应功能区时，将 `/.well-known/oauth-protected-resource`（到 `mcp`）和 `/.well-known/oauth-authorization-server`（到 `user-management`）原样路由，不去掉任何前缀。
- 更新上传 `PUT /api/update-management/updates/artifacts/<token>/content` 路由到 `update-management`。不要缓冲请求正文，因为服务在读取正文之前先完成认证。
- 更新下载 `GET /api/update-management/updates/download/<artifact>` 路由到 `update-management`。不要把其查询字符串写入访问日志，因为授权凭据就在其中。

你不需要隐藏 `/auth/` 路径的规则，也不能路由到名为 `internal-auth` 的 Service 端口。Chart 的网络策略（`networkPolicy.enabled`，`dcctl` 安装时关闭）还可以将该端口限制为实例自身的命名空间。参见[不会离开集群的端点](../concepts/security-model.md#internal-endpoints)。

#### 实例命名空间 {#instance-namespace}

初始化同时检查命名空间。实例拥有 `dci-<id>`：dcctl 在其中写入根密钥、代理 TLS 密钥对和所有数据库凭据，`dcctl destroy` 会删除整个命名空间。因此，已存在却没有 `devicechain.io/instance=<id>` 标签的 `dci-<id>` 会在任何写入前被拒绝。

只有 dcctl 会创建 `dci-` 前缀的命名空间。常见原因是此前对同一实例执行的 `dcctl destroy` 尚未完成。拒绝消息会指出原因和完成删除的命令 `dcctl destroy <provider> <id>`。仍在删除中的命名空间也会被拒绝，直到删除完成。

如果命名空间是你有意创建的，用于自定义配额、策略或 RBAC，请将其交给实例，再重跑初始化：

```bash
kubectl label namespace dci-<id> devicechain.io/instance=<id>
```

#### 实例名称 {#instance-names}

实例名称只能包含小写字母、数字和 `-`，最多 50 个字符。名称直接用作实例数据库及该数据库的登录，也用于命名空间 `dci-<名称>` 和 Helm release `dc-<名称>`。Helm release 最长 53 个字符，扣除 `dc-` 后实例名称最多 50 个字符。

独立实例命名空间引入前构建的实例，其代理和事件存储位于共享的 `dc-system` 中，无法原地迁移。初始化会拒绝并提示先删除，再重新初始化。

### 初始化步骤 {#bootstrap-steps}

以下是运行时打印的步骤（如 `[8/11] Install instance (Helm)`），可根据错误中的步骤在此定位：

1. **准备本地镜像仓库**——仅开发者 `--build` 路径：创建本地镜像仓库，将所有镜像构建并推入。使用已发布镜像时此步骤不执行，并提示原因。它位于第一步，因为后续 chart 引用的镜像由此生成。
2. **取得集群锁**——创建 Operator 命名空间，在任何应用操作前取得**集群锁**。持锁期间，针对同一集群的第二个 `dcctl bootstrap` 会被拒绝。详见[集群锁](./cluster-lock.md)，包括集群已被其他人占用时的处理方法。
3. **拒绝重建运行实例**——如果实例已运行，除非你在执行恢复或使用了 `--allow-legacy-db-removal`，否则会停止。此检查在锁之后，避免并发初始化使读到的状态失效；在实例写入之前，避免覆盖正在运行的实例。试运行也会报告实际运行将拒绝的情况。配置文档存在表示实例运行中，除非声明记录首次初始化未完成，此时允许继续完成。无法读取声明时停止，不猜测状态。
4. **检查其他实例占用的资源**——查询其他实例的 Ingress 主机名和本地 MQTT 端口。主机名冲突时停止。同时检查 `dci-<id>`；已存在却不属于本实例或仍在删除中时停止。此步骤在任何写入之前执行，拒绝不会留下资源。本地 MQTT 端口已被占用只报告，不停止。试运行也报告实际运行将拒绝的情况。详见[一个集群上的多个实例](#several-instances)，包括如何通过标签交接自建命名空间。
5. **声明实例**——向集群写入实例**声明**：所属提供方与集群、配置档、镜像版本，以及数据库是否从归档恢复。随后读取声明，后续步骤使用读回的内容，而非生成它的标志。实例的真实记录位于集群，详见[实例声明](./kubernetes-operator.md#instance-declaration)。构建实例时（第 3 步未找到配置文档，或首次初始化尚未完成），声明还包含 `core.devicechain.io/bootstrap-unfinished: "true"` 注解。成功结束时，在记录 `Ready` 的同一次写入中删除注解。
6. **生成配置**——确定实例 ID、命名空间和配置档，准备代理登录凭据、callout 签发者密钥、跨服务认证密钥及**密钥存储根密钥**。此步骤会复用上次运行保存的凭据，即使上次已写入配置文档。代理已有证书颁发机构时会沿用它，缺少时才会创建。每次运行都会重新签发服务器证书。此步骤在配置代理前将代理凭据记录到本机；代理先于实例配置，且配置后凭据无法从集群恢复，本地记录使中断后能够重跑。默认情况下，根密钥还会托管至你保管的加密文件，详见[灾难恢复](./disaster-recovery.md)。
7. **应用基础设施**——通过 [terraform-exec](https://github.com/hashicorp/terraform-exec) 对嵌入的 OpenTofu 配置执行 `tofu apply`。仅处理本实例：命名空间中的 NATS 代理和 TimescaleDB 事件存储，状态保存在 `~/.devicechain/instances/<instance>/infra`；同时在共享关系型数据库上创建实例自己的登录和数据库。集群共享前置组件由 [`dcctl install`](#install) 安装，不在此重新应用。后续运行是增量操作。
8. **安装实例（Helm）**——写入实例**配置文档**，并为使用领域专属凭据的服务分别写入运行时和迁移用的 Secret。再通过 Helm Go SDK 部署 chart，并等待工作负载就绪。后续运行的第 3 步检查此文档；运行还需成功结束，实例才算运行中。
9. **等待就绪**——轮询每个启用领域的 Deployment，直到全部滚动至本次生成的配置。这是 Helm 等待之外的显式确认。仅有可用副本不足，因为即将被替换的旧 Pod 也可能可用；还需新模板已被观察、全部副本按新模板重建，且没有旧副本仍在运行。`dcctl upgrade` 使用相同检查。随后最多等待 15 分钟，直到事件存储的所有实例加入，因为仅主实例就绪便足以让服务就绪。缺少实例时，错误指出数据库和就绪实例数；不会回滚，再运行相同 `dcctl bootstrap` 即可完成。
10. **均衡消息代理的主节点分布**——尝试将符合条件的流和消费者的主节点分散到各代理服务器。此步骤失败时只会发出警告。
11. **报告访问信息**——打印命名空间、超级用户邮箱、密码保存位置和访问方式。密码本身只显示一次，且仅当输出为终端时显示：在生成它的运行中，或完成此前尚未显示密码便失败的初始化时；管道或重定向的输出会改为指明 Secret `dci-<instance>-superuser`。

:::tip `Ctrl+C` 可正常停止运行
中断会让基础设施工具正常完成当前操作并写入状态，再释放集群锁，之后重跑即可。第二次 `Ctrl+C` 立即退出，放弃两者。详见[中断运行](./cluster-lock.md#interrupt)。

如果运行是被强行终止而不是被停止的（进程被杀掉，或终端被关闭），重跑前还有两道关。集群锁仍被持有，所以重跑会先等待租约过期，然后提示该占用看起来已过期，并给出 [`dcctl instances reclaim`](./cluster-lock.md#reclaim)，在确认原进程确实已经消失后再运行它。托管文件则无需你操作：如果该次运行已经越过第 6 步，重跑会识别出它先前写下的文件，检查你提供的口令能否打开它，并复用其中的密钥而不是再生成一个，输出中会说明这一点。因此恢复只需两步，即 reclaim 和重跑，并使用与之前相同的托管口令。只有当它无法确认该文件属于这个半成品实例（口令不同，或文件来自已不存在的实例）时，才会停在 `an escrow artifact for instance ... already exists`，该消息会说明该怎么做。

已到第 8 步时，重跑仍可完成，因为首次成功结束前第 3 步允许继续。但第 8 步期间的**第二次** `Ctrl+C` 可能使 Helm release 留在进行中状态。重跑会在第 8 步报错 `another operation (install/upgrade/rollback) is in progress`，dcctl 不自动清除此状态。用 `dcctl destroy` 删除，再重新初始化。
:::

嵌入的制品与平台正式发布的制品相同，因此初始化使用真实部署，不会与生产部署偏离。

### 默认备份目的地 {#default-backup-destination}

数据库备份需要目的地。默认是 `dcctl install` 安装在 `dc-system` 命名空间的单副本 **MinIO**。因此默认安装的实例确实归档预写日志，而不是安装了备份插件却没有可用存储。

:::info 默认备份目的地使用 AGPL 组件
MinIO 采用 AGPL-3.0 许可证。社区 MinIO 于 2026 年 4 月归档，不再发布官方镜像，因此 DeviceChain 使用持续维护分支的构建（`cgr.dev/chainguard/minio`），以摘要固定版本，由节点从 `cgr.dev` 拉取。只有 DeviceChain 发布更新摘要时，修补版本才进入集群。要避免该许可证及依赖，请使用集群外部存储。
:::

这些情况不影响 DeviceChain 自身的 Apache-2.0 许可证。平台只引用镜像，不构建、修改或再分发，通过 S3 HTTP API 访问。但组件确实运行在**你的**集群中，许多组织无论用途如何都不允许 AGPL 软件。

生产环境建议使用集群外部存储，还因为集群内存储桶与集群共享故障域，无法承担灾难恢复。向 `dcctl install` 传入 `--backup-credentials-file`，指定已有对象存储。详见[灾难恢复](./disaster-recovery.md)和 OpenTofu 配置的 `backup_destination`。

#### 恢复窗口 {#backup-retention}

每个数据库独立保留恢复窗口，即可恢复到其中任意时间点的范围。保存租户、用户、设备、规则、密钥及设备最后已知状态的关系型数据库保留 **30 天**，由集群 OpenTofu 配置中的 `backup_retention_rdb` 设置。每个实例的事件存储保留 **7 天**；在实例 OpenTofu 状态目录（`~/.devicechain/instances/<instance>/infra/instance/`）内的 `terraform.tfvars` 中设置 `backup_retention_tsdb`。所有实例 `dcctl` 应用操作，包括升级，都会读取它。关系型数据库窗口较长，因为缺少它就无法重建实例，错误迁移或误删除往往数天后才被发现。事件历史量大，有独立的[数据生命周期](../concepts/architecture.md)，其日志会占用备份存储。

窗口格式为整数加单位：`d` 表示天，`w` 表示周，`m` 表示**月**而非分钟。其他格式在应用之前被拒绝。空窗口保留所有备份。扩大窗口需要更多备份容量，见下文。

#### 备份存储容量 {#backup-store-size}

默认备份存储为 160 GiB。持续摄取时，归档预写日志随写入率增长。早期 GKE 测量中，
两数据库合计每个摄取事件最多约产生 1.9 KB 的归档 WAL；这是归档容量预留，
与事件存储中的[每个已存储事件 756 字节](./tuning-an-instance.md#event-store-sizing)不同。
请为两数据库的归档 WAL 和完整基础备份预留空间，并实测用量，检查事件存储卷是否会先于备份存储填满。

以下情况下，备份存储可能先填满：

- **多个实例持续摄取。** 备份存储属于集群，每个实例都增加归档。每个此类实例约需额外 160 GiB，或通过 `--backup-credentials-file` 使用自行管理的对象存储，这也是推荐生产配置。
- **事件存储填满需要超过约一天。** 存储保留每个数据库[恢复窗口](#backup-retention)中每天的一份完整基础备份，以及此后的日志。默认窗口下为关系型数据库 32 份压缩副本、事件存储 9 份压缩副本，并需与日志共同放入 160 GiB。关系型数据库通常仅为兆字节规模，因此实践中事件存储压缩后须远小于约 17 GiB。
- **实例以保留窗口（`retentionDays`）限制数据量。** 事件存储不会填满，但仍归档一周日志；关系型数据库归档 30 天日志，设备最后已知状态更新使其随摄取增长。一次小型高频上报设备群测量中，关系型数据库备份约占存储的 14%。按此比例，持续约每秒 100 个事件就会填满默认存储，尚未计入基础备份。大型或低频设备群未测量，其占比可能更高；若全部都是关系型日志，则约每秒 35 个事件便会填满。
- **扩大事件存储。** 事件存储卷每增加 1 GiB，此处约需增加 5 GiB。

此时[备份归档停止](./observability.md#backup-archiving)中的告警提供预警：占用 85% 时触发 `BackupDestinationAlmostFull`，快速增长触发 `BackupDestinationFillingFast`，归档停止后触发 `PostgresWALArchivingFailing`。基础备份一次性写入，因此超过 85% 的存储可能被下次夜间备份填满，应在首个告警时处理。存储满后，集群所有实例停止归档，各数据库在自身卷上保留未发送日志，直到卷也填满、数据库停止。

每个数据库以 zstd 压缩归档日志。上述 1.9 KB、每秒 100 和 35 个事件来自本版本为事件日志启用压缩、时间优先键和 zstd 归档之前，当时归档使用 gzip，因此估计偏大。本版本基准中，事件存储归档 WAL 约为每个已存储事件 0.47 KB。关系型数据库占比未重新测量。同一日志上，zstd 输出比 gzip 小 2% 至 16%，不会使归档变大。空闲数据库提前关闭的段约 16 KiB，仍使用 gzip 的数据库约 32 KiB。

容量在 `dcctl install` 首次创建存储时确定。重跑安装（包括升级第一步）和直接 `tofu apply` 都保留当前容量。如果 StorageClass 支持卷扩容，可执行：

```bash
kubectl -n dc-system patch pvc dc-object-store-data \
  -p '{"spec":{"resources":{"requests":{"storage":"320Gi"}}}}'
```

kind 不强制卷大小限制，可使用宿主机可用磁盘。

缩短恢复窗口（事件存储的 `backup_retention_tsdb`、关系型数据库的 `backup_retention_rdb`）不能解决摄取压力：历史虽少，仍保留至少一整天日志，并以牺牲恢复范围换取空间。[备份归档停止](./observability.md#backup-archiving)中的告警会在存储或数据库卷填满之前提醒。

#### 卷快照基础备份 {#snapshot-base-backups}

存储驱动支持 CSI 卷快照的集群可用 `dcctl install --backup-snapshot-class <class>`，将每日数据库基础备份改为磁盘卷快照，而非备份存储中的完整副本。不传标志时行为不变。

- **不变部分。** 数据库仍持续向备份存储归档预写日志。每周日 04:00 仍向存储写入完整基础备份，因为存储只能依据其中的基础备份清理旧日志；缺少它会保留所有段直至填满，而且所有恢复都读取备份存储。
- **快照类。** 类必须已存在，设置 `deletionPolicy: Delete`，并属于数据库卷使用的存储驱动，通常为默认 StorageClass 的驱动。`dcctl install` 在任何改动之前检查三项；每次 `dcctl bootstrap` 也检查，及时发现安装后被删除的类。集群需 CSI 快照控制器：Google Kubernetes Engine 和 Azure AKS 的磁盘驱动包含它；Amazon EKS 需先安装快照控制器插件。
- **保留。** CloudNativePG 不删除旧快照；DeviceChain Operator 每十分钟执行清理，保留数据库[恢复窗口](#backup-retention)内所有快照及窗口之前最新的一份，删除其他快照，同时删除提供方副本。停止清理会触发 `DatabaseSnapshotPruningStalled`。每次检查时间记录在计划的 `devicechain.io/snapshot-retention-checked-at` 注解中。
- **恢复及删除限制。** 恢复不读取快照。`--restore-rdb-from`、`--restore-tsdb-from` 读取备份存储中最新每周基础备份及后续日志，可能重放最多一周日志。销毁实例时删除其命名空间及快照；删除 `dc-system` 时删除关系型数据库快照。云提供方快照可比集群存活更久，提供方副本删除可能在命名空间消失后才完成。如果此前删除集群，快照会留在提供方，包含数据库内容及租户删除已移除的数据，直到你手动删除；之后没有组件清理它们。删除集群前，检查 `kubectl get volumesnapshotcontent`，确认 `VOLUMESNAPSHOTNAMESPACE` 列没有 `dc-system` 或实例命名空间；删除后检查提供方快照列表。[Google Kubernetes Engine 指南](https://github.com/devicechain-io/devicechain/blob/main/deploy/gke/README.md#tearing-it-down)给出 GKE 命令。
- **备份存储影响。** 每个数据库最多额外保留一周日志，即恢复窗口之前最新每周基础备份开始的日志。完整副本减少，但以日志为主时会更早填满。按默认窗口、容量及上述关系型占比，持续约每秒 60 个事件填满存储，而非 100；若全部为关系型日志，约每秒 29 个事件。前述告警仍适用。默认容量不变：[上述](#backup-store-size)计算包含每数据库一份完整基础备份及满事件存储对应日志，不受基础备份计划影响。数据库创建时及每周仍有完整基础备份进入存储，所以两种方式均为 160 GiB。
- **集群级设置。** 所有实例遵循此设置。与其他[安装设置](#re-running-install)相同，有实例运行时拒绝改变。

快照告警详见[备份归档停止](./observability.md#backup-archiving)。

## 前置条件 {#prerequisites}

- **Kubernetes 1.29 或更新版本**及指向它的 kube-context。最低版本来自 CloudNativePG chart，更早版本拒绝安装。`dcctl preflight` 提前检查，避免写入根密钥托管文件后才在初始化中失败。`local` 提供方使用 kind 集群，由 `dcctl install local` 创建（`--cluster <name>`，默认 `devicechain`）。传 `--kube-context <name>` 可使用已有 kind、minikube、k3d 或 docker-desktop 集群。
- **默认 StorageClass 上的持久卷磁盘。** 非本地集群（非 kind、minikube、k3d、docker-desktop、rancher-desktop）使用默认设置，没有 `--compact`、`--no-cnpg`、`--no-monitoring`、`--backup-credentials-file` 时，`dcctl install --ha` 为集群申请 204 GiB，包括三个关系型数据库卷、160 GiB [备份存储](#backup-store-size)和 Prometheus。每实例再申请 144 GiB，用于三个事件存储卷及三个代理卷；单实例集群合计 348 GiB。无 `--ha` 时集群 188 GiB，每实例 48 GiB。每个额外持续摄取实例还需增加约 160 GiB 备份容量，详见[备份存储容量](#backup-store-size)。云环境先核对磁盘配额。新的 Google Cloud 项目每区域 SSD 默认 500 GB 配额，每 GiB 卷按一 GB 计，两种 GKE 磁盘类均计入。单实例卷容量低于配额；[GKE 指南](https://github.com/devicechain-io/devicechain/blob/main/deploy/gke/README.md#before-you-start)使用标准启动盘，计入不同配额，因此默认高可用单实例也适用。平衡型或 SSD 启动盘则计入 SSD 配额。指南说明多实例需申请的配额。本地集群监控不使用持久卷，kind 不强制容量。
- **满足请求的 CPU 和内存。** 非 `--compact` 时，处理每个事件的五个服务合计请求约 4 CPU；`--ha` 下 `event-management` 两个 Pod，合计约 5 CPU。每个 NATS 服务器请求 500m CPU 和 768Mi 内存，高可用下有三个，另需其他服务、数据库和集群组件资源。无法容纳的 Pod 保持 `Pending`，安装等待至超时。各项见[服务容量配置](#service-sizing)；笔记本等资源有限集群使用 [`--compact`](#--compact)。
- **OpenTofu 1.10 或更新版本**（`tofu`，也支持 `terraform` 1.10 或更新）位于 `PATH`。`dcctl` 使用它部署基础设施，安装见 [opentofu.org](https://opentofu.org)。`dcctl preflight local` 提前检查工具及环境，并拒绝早于 1.10 的版本，因此旧的二进制文件会在创建任何资源之前就让运行停止。
- **`kubectl`** 位于 `PATH`；由 `dcctl` 管理 kind 集群时还需 **`docker`** 和 **`kind`**。缺少本次运行所需的工具会使预检失败。只有本地 kind 集群或 `--build` 才需要 Docker：使用已发布镜像安装到 `--kube-context` 指定的集群时，既不检查也不使用它。需要时，其守护进程必须可访问：Linux 上为 Docker Engine，macOS 和 Windows 上为 Docker Desktop。
- **空闲的主机端口 80、443 和 1883-1885**（本地 kind 集群使用）。集群会将它们发布出来，分别用于控制台、HTTPS 和 MQTT（1884 和 1885 供第二个和第三个本地实例的代理使用）。`dcctl preflight local` 会在端口被占用时失败并指出占用它的容器，而不是让集群创建时才因 Docker 的绑定错误而失败。
- **默认只能从本机访问。** `dcctl install local` 创建的 kind 集群将这些端口发布在 `127.0.0.1` 上，因此控制台和 MQTT broker 只在本机响应。如需从网络中的其他机器（设备、手机、另一台电脑）访问，请使用 `dcctl install local --expose-lan`（或 `dcctl setup local --expose-lan`）创建集群，它会在所有网络接口上发布这些端口。请仅在可信网络中这样做，并且不要与 `--no-tls` 或 `--dev` 一起使用，因为它们通过明文 HTTP 提供控制台登录。kind 在创建集群时确定其端口，因此该选项对已存在的集群不起作用：如需更改，请删除并重新创建集群。
- **在 Linux 上，需要调高 inotify 限制。** 对于本地 kind 集群，`dcctl preflight local` 要求 `fs.inotify.max_user_instances` 至少为 256，而原装 Ubuntu 24.04 默认只有 128，因此它会在此处失败并打印要运行的命令。第一行调高该限制（第二行 `max_user_watches` 仅是警告），`/etc/sysctl.d` 使其在重启后依然有效：

  ```bash
  echo 'fs.inotify.max_user_instances=512' | sudo tee /etc/sysctl.d/99-kind.conf
  echo 'fs.inotify.max_user_watches=524288' | sudo tee -a /etc/sysctl.d/99-kind.conf
  sudo sysctl --system
  ```
- **`ko`** 仅 `--build` 源码构建需要，缺少时预检警告而非失败。

## 镜像来源 {#image-source}

默认从 `ghcr.io/devicechain-io` 部署**已发布镜像**，无需构建：

```bash
dcctl bootstrap local my-instance
```

源码检出可使用 `--build` 构建后部署：通过 [`ko`](https://ko.build) 构建每个服务与 Operator，通过 `docker build` 构建 Web 控制台，推入本地仓库后按引用部署：

```bash
# from a source checkout; requires Docker + ko
dcctl bootstrap local my-instance --build
```

`--build` 默认使用本地镜像仓库和 `dev` 标签。初始化时会部署实例镜像。如果你还要部署从源码构建的 Operator，请先运行 `dcctl install local --build`。

## 初始化标志 {#useful-flags}

| 标志 | 用途 |
|------|---------|
| `--cluster <name>` | `local` 提供方：创建实例的 kind 集群，默认 `devicechain`。必须已[安装](#install)，初始化不创建集群。 |
| `--kube-context <name>` | 通过此 kube-context 选择已安装集群。 |
| `--size <size>` | 实例的规格预设：`base`（默认）、`perf-12k`、`perf-16k` 或 `perf-20k`。`perf-20k` 是吞吐量目标，确认延迟尚未验证。记录在实例上，每次升级都会重新应用。`--values` 覆盖文件和自行声明的 OpenTofu 变量优先。见[选择规格](./sizing.md)。 |
| `--profile <profile>` | 功能领域配置档：默认 `default` 标准系统；`full` 包含全部，增加 AI 推理、出站连接器、MCP、Sparkplug B 摄取、LwM2M 摄取和 `automation`，空中（OTA）更新管理已包含在 `default` 中；还可选 `telemetry` 或 `ingest-only`。 |
| `--enable-area <area>` | 在配置档之外额外部署一个功能领域，例如 `--enable-area outbound-connectors`。可重复使用。要为已在运行的实例添加，见[稍后添加功能领域](#enable-area)。 |
| `--build` | 将源码镜像构建至本地仓库，开发路径需源码、Docker、ko。 |
| `--registry` / `--version` | 覆盖镜像仓库或标签，默认已发布 `ghcr.io/devicechain-io`；`--build` 时为 `localhost:5000` 和 `dev`。 |
| `--host <name>` | 暴露实例的 Ingress 主机名，默认 `devicechain.local`。本地使用 `localhost` 无需修改 `/etc/hosts`。 |
| `--no-tls` | 使用纯 HTTP 而非自签名证书。配合 `--host localhost` 可免配置访问 `http://localhost/`，无证书警告。未安装 cert-manager 的集群默认启用，拒绝 `--no-tls=false`，因为无法签发证书。 |
| `--object-store <none\|filesystem\|s3>` | 实例存放租户标志和更新制品的位置。默认值：dcctl 自己创建的集群上为一个小型文件系统卷，用 `--kube-context` 指向的集群上为无。可用 `--object-store-*` 标志调整；参见[对象存储](#object-store)。 |
| `--dry-run` | 打印各步骤行为，不改变内容、不取得集群锁，但仍报告其他操作者是否持锁。 |
| `--skip-preflight` | 跳过环境检查。 |
| `--escrow-passphrase-file <path>` | 从文件读取根密钥托管口令，不交互提示，见下文。 |
| `--escrow-file <path>` | 将托管文件写至 `~/.devicechain/escrow/` 之外。 |
| `--no-escrow` | **不**托管根密钥，仅用于可丢弃实例；`--dev` 隐含此设置。之后仍可增加托管，见[托管协调](./disaster-recovery.md#escrow-reconcile)。 |
| `--restore-root-key <path>` | 灾难恢复：从托管文件恢复根密钥而非生成。仅在该密钥有可解密内容时接受，即关系型存储已有此实例数据库（见[恢复实例](./disaster-recovery.md#recover)）或正在完成此前半建实例。`dcctl destroy` 后两者均不成立，因此**拒绝**此标志：同名新实例生成自己的密钥，应不带标志初始化，并先移开旧托管文件，因为初始化不覆盖它。`dcctl secrets escrow show <path>` 显示文件所属实例。 |

### 根密钥托管 {#escrow}

初始化将实例**密钥存储根密钥**的加密副本写入 `~/.devicechain/escrow/<instance>-rootkey.escrow`，使用你选定的口令封存。口令通过交互提示、`--escrow-passphrase-file` 或 `DCCTL_ESCROW_PASSPHRASE` 提供。

默认启用托管。非交互运行未提供口令时**失败**，不会无托管继续：

```bash
# automation
DCCTL_ESCROW_PASSPHRASE="$(pass show devicechain/prod-escrow)" \
  dcctl bootstrap local prod --yes

# a throwaway instance
dcctl bootstrap local scratch --dev
```

:::danger 需要保留的实例必须保存此文件
根密钥保护实例保存的所有机密。Bootstrap 将它写入存储在集群 etcd 中的专用 Kubernetes Secret `dci-<id>-root-key`，且 **DeviceChain 备份不包含 etcd**。没有此文件，将数据库备份恢复到新集群后，恢复的机密将无法解密。请提前阅读[灾难恢复](./disaster-recovery.md)。
:::

保存机密的领域无法解密凭据时拒绝启动。用户管理服务也在其中：它封存令牌签名密钥，因此所有用户无法登录。问题会立即显现，但届时已无法补救。[灾难恢复](./disaster-recovery.md)说明完整流程。

使用 `--no-escrow` 或 `--dev` 创建的无托管实例可之后补充，无需重建。向 `dcctl upgrade` 提供口令会写入缺失文件，每次升级也检查已有文件。见[托管协调](./disaster-recovery.md#escrow-reconcile)。

### 对象存储 {#object-store}

租户的品牌标志和更新制品保存在对象存储中，而不是数据库里。没有对象存储时，声明更新制品会被拒绝并返回
`OBJECT_STORE_NOT_CONFIGURED`，上传标志则返回 `503`。对象存储属于**固定配置**：在初始化时选定，写入实例挂载的配置，并通过滚动重启 Pod 生效，
不是运行时设置。

| 模式 | 效果 |
|------|------|
| `--object-store filesystem` | 由 chart 创建的卷，并挂载到使用对象存储的服务。用 `--object-store-size` 设置大小（默认 `5Gi`），用 `--object-store-storage-class` 选择存储类（默认使用集群的默认存储类）；当多个 Pod 需要共享时使用 `--object-store-access-mode ReadWriteMany`（需要支持该模式的存储类）。 |
| `--object-store s3` | AWS S3 或 MinIO 等兼容 S3 的服务上的存储桶。提供 `--object-store-s3-bucket`，以及 `--object-store-s3-region` 或 `--object-store-s3-endpoint`（MinIO 还需 `--object-store-s3-path-style`）。 |
| `--object-store none` | 不使用对象存储。 |

省略 `--object-store` 时，由 dcctl 自己创建的集群（本地 kind 集群）会得到 `5Gi` 的文件系统存储，因此标志和制品开箱即用。
用 `--kube-context` 指向的集群在你做出选择之前不会得到对象存储：是否存在合适存储类的卷、是否更希望使用存储桶，由你决定。

不适用的标志会被拒绝，而不是被忽略。例如 `--object-store filesystem` 搭配存储桶、`s3` 搭配卷大小，或 `none` 搭配任何细节参数，
都会在创建任何资源之前失败。

#### S3 凭据 {#object-store-s3-credentials}

访问密钥永远不是命令行标志，不是实例记录的字段，也不会写入实例配置。请改为让 dcctl 指向一个已存在的 Kubernetes Secret：

```bash
kubectl -n storage create secret generic minio-keys \
  --from-literal=AWS_ACCESS_KEY_ID=... --from-literal=AWS_SECRET_ACCESS_KEY=...

dcctl bootstrap local prod --object-store s3 \
  --object-store-s3-bucket dc-objects --object-store-s3-endpoint https://minio.example.com:9000 \
  --object-store-s3-path-style --object-store-s3-credentials-secret storage/minio-keys
```

取值为 `<namespace>/<name>`。在创建任何资源之前，dcctl 会检查该 Secret 存在且包含这两个密钥，然后只把这两个密钥复制到实例命名空间中
由 dcctl 拥有的 Secret，服务通过 AWS SDK 常用的环境变量读取。每个值末尾的单个换行符会被去除（用 `kubectl create secret --from-file`
写入的密钥会带一个）；其他任何空白或控制字符都会被拒绝。任何拒绝信息都不会打印出值。

轮换密钥时，更新你的 Secret 并运行 `dcctl upgrade`。升级会复制新的值，并在读取它们的 Pod 上标注这些值的摘要，因此即使发布版本没有变化，
Pod 也会重启并使用新密钥。

为此，dcctl 需要你的 kubeconfig 凭据具备以下权限：对你的 Secret 所在命名空间中 Secret 的 `get`，以及对实例自身命名空间
（`dci-<instance>`）中 Secret 的 `create` 和 `update`。

在 dcctl 自己创建的集群（本地 kind 集群）上，Pod 没有可回退使用的云身份，因此不带凭据 Secret 的 `--object-store s3` 会被拒绝。
在云集群上可以省略该标志，改为给 Pod 提供身份：实例配置文件，或通过 chart 的 `serviceAccount.annotations` 设置的 IAM
服务账号角色注解。dcctl 不会替你设置该注解。

#### 保留对象存储 {#object-store-persistence}

这一选择记录在实例的声明中，因此 `dcctl upgrade` 和另一位运维人员重建的对象存储与实例创建时完全一致。声明中保存的是 Secret 的名称，
绝不是其内容。对已存在的实例再次运行 `dcctl bootstrap`（完成中断的初始化、重试恢复）时，如果没有给出任何 `--object-store*` 标志，
则保留已声明的对象存储，而不是用默认值覆盖它。

dcctl 和 Instance 资源本身都会拒绝那些会使对象存储中的内容失去归属或丢失的更改：移除对象存储、在文件系统和 S3 之间切换、缩小卷、
更改其存储类或访问模式，以及更改存储桶、端点或区域。允许扩大卷、更改保存凭据的 Secret 以及更改路径样式。

没有对象存储的实例不会在 `dcctl upgrade` 时获得对象存储，因为升级没有对象存储相关标志。要给它一个对象存储，请销毁后带上该标志重新初始化。

在 dcctl 创建的集群上，使用对象存储的 Pod 会被一起调度到同一个节点，因为 `ReadWriteOnce` 卷只能挂载到一个节点。在其他任何集群上，
如果某个区域组合会让多个 Pod 挂载同一个 `ReadWriteOnce` 对象存储，dcctl 会在创建任何资源之前拒绝；请改用
`--object-store-access-mode ReadWriteMany` 并搭配支持该模式的存储类，或使用 S3。

chart 会给对象存储的卷加上 `helm.sh/resource-policy: keep`，因此之后对值的更改不会让 Helm 删除已存储的标志和制品。
`dcctl destroy` 会删除实例的命名空间，卷也随之删除。若要在保留实例的同时有意删除卷，请运行
`kubectl -n dci-<instance> delete pvc dci-<instance>-blob`。

### 客户端地址与受信任代理 {#trusted-proxies}

有些端点按客户端地址限制请求速率，设备自注册就是第一个。位于 ingress 控制器之后时，服务在连接上看到的地址是控制器的 Pod，因此除非告知服务信任控制器写入的 `X-Forwarded-For` 头，否则其后的所有设备会按每个控制器 Pod 共用同一份配额，陌生人耗尽该配额会让所有设备一起收到 `429`。

因此 `dcctl bootstrap` 和 `dcctl upgrade` 会为实例生成 `infrastructure.http.trustedProxies`：即集群的 Pod 地址范围，取自各节点的 Pod CIDR 并合并为尽可能少的前缀。无论 ingress 控制器被调度到哪里，它都运行在该范围内。该列表会记录在实例上，因此无法读取节点的升级会保留它，能够读取节点的升级则会跟随集群的扩容。若集群的节点不暴露 Pod 地址范围（某些 CNI 自行分配 Pod 地址），则不会生成列表，并且每次运行都会给出警告，请自行指定该范围。

要自行设置，请在 `bootstrap` 或 `upgrade` 上传入 `--trusted-proxies`（CIDR，可重复或以逗号分隔）。显式列表会被之后的每次升级原样保留；`--trusted-proxies=auto` 让实例恢复为自动推导。

边缘还必须满足下面这些条件，否则服务所信任的头并不是客户端的地址：

- 使用新安装所用的 Traefik 时，无需设置任何东西。它的入口点不信任任何自带的转发头，因此会丢弃客户端发来的所有 `X-Forwarded-*` 和 `X-Real-Ip`，并把真实的 TCP 对端写入 `X-Forwarded-For`。它的 Service 必须保留客户端地址：安装会在 Traefik 的 LoadBalancer Service 上设置 `externalTrafficPolicy: Local`。这在直接透传连接的负载均衡器上保留客户端地址（GKE、AKS、AWS 网络负载均衡器 NLB）。设置 `Local` 的原因：默认值（`Cluster`）下，云负载均衡器的流量会被源地址转换为节点地址，互联网上的所有设备将按节点共享同一份配额。设为 `Local` 后，负载均衡器只会把流量发往运行 Traefik Pod 的节点（通过对该 Service 的健康检查判断）。HA 安装会运行两个 Traefik 副本，由偏好型反亲和性分散到不同节点，并由 `minAvailable: 1` 的 PodDisruptionBudget 在节点排空期间保持可用，因此在滚动更新或节点丢失期间负载均衡器仍有可用目标。非 HA 安装运行一个，把宿主机端口交给 Traefik 的本地集群也是一个，因为两个 Pod 无法共用这些端口。OpenTofu 变量 `traefik_replicas` 可指定其他数量。
- 在 AWS 上，未加注解的 LoadBalancer Service 会得到经典负载均衡器。它代理 TCP，控制器看到的是负载均衡器自身的地址，`Local` 无法带回客户端地址。在 EKS 上请使用 `dcctl install --aws-nlb`，它取值 `traefik`、`nginx`、`all` 或 `none`：给所指控制器的 LoadBalancer Service 添加 `service.beta.kubernetes.io/aws-load-balancer-type: nlb` 注解，而 NLB 会透传客户端地址。`traefik` 只更改 Traefik 的 Service，迁移期间应使用它，这样 `ingress-nginx` 继续使用它的经典负载均衡器提供服务；`nginx` 只更改 `ingress-nginx` 的，`all` 两者都改，`none` 则关闭两者。不加此标志时，每个 Service 保持现状。更改现有 Service 会打印警告，因为 AWS 会**替换其负载均衡器，主机名也随之改变**：之后要重新指向 DNS。首次安装或重复当前状态不会打印任何内容。
- 在仍运行 `ingress-nginx` 的集群上使用它时，保持 `use-forwarded-headers` 关闭（dcctl 的 install 就是如此）。这样控制器会把真实的 TCP 对端写入 `X-Forwarded-For`。安装出于同样的原因，也会在它的 LoadBalancer Service 上设置 `externalTrafficPolicy: Local`，AWS 上的同样限制也适用：`--aws-nlb nginx` 或 `--aws-nlb all` 同样覆盖它的 Service。HA 安装会运行两个 `ingress-nginx` 副本并分散到不同节点，以便在滚动更新或节点丢失期间负载均衡器仍有可用目标（可通过 `ingress_nginx_replicas` 指定其他数量；只有一个副本时，它重启期间没有可用目标）。自带的控制器需要同样的设置，或由负载均衡器提供 PROXY 协议。
- 位于自行追加该头的七层负载均衡器之后时（Google Cloud HTTP(S) 负载均衡、你自己运营的代理），用 OpenTofu 变量 `traefik_trusted_proxy_cidrs` 把负载均衡器的地址范围告知 Traefik，并让 `--trusted-proxies` 在 Pod 地址范围**之外**再加上负载均衡器的范围。Traefik 会把代理的地址追加到链中，服务则从右向左遍历这条链：如果只信任 Pod 地址范围，遍历会停在代理处，所有客户端就会共用一份配额。对 `ingress-nginx`，对应的做法是开启 `use-forwarded-headers`，并把 `proxy-real-ip-cidr` 设为这些范围。

显式的 `--trusted-proxies` 会**替换**推导出的 Pod 地址范围，而不是在其基础上追加。只要传入它，就要同时列出 Pod 地址范围和其他所有受信任的跃点。

同一运营商地址之后的大量用户（运营商级 NAT）仍共用一份配额。这是以源地址为键的固有限制，这些设置无法解决。

## 安装标志 {#install-flags}

以下属于 [`dcctl install`](#install)，描述集群设置，所有初始化实例均遵循。它们不是 `dcctl bootstrap` 标志。

| 标志 | 用途 |
|------|---------|
| `--cluster <name>` | `local` 提供方的 kind 集群，默认 `devicechain`，不存在时创建。 |
| `--kube-context <name>` | 安装至此 kube-context 指向的已有集群，`dcctl` 不创建或删除它。 |
| `--compact` | 小资源配置，见下文。 |
| `--size compact` | 等同于 `--compact`，后者会保留。接受 `base`，表示不使用预设。`perf` 规格按实例在 `dcctl bootstrap` 上选择。见[选择规格](./sizing.md)。 |
| `--ha` | 高可用，至少需 **3 个可调度节点**，见下文。 |
| `--no-tls` | 配合 `--compact` 不安装 cert-manager，也无数据库备份；`--compact --no-tls=false` 保留两者。不带 `--compact` 时拒绝；实例纯 HTTP 用 `dcctl bootstrap --no-tls`。 |
| `--no-monitoring` | 不安装 Prometheus 和 Grafana 监控栈。 |
| `--no-cnpg` | 不安装 CloudNativePG Operator 和数据库备份插件。用于**已有 CloudNativePG** 的集群，因为 Helm 无法接管其他安装器创建的对象，不传时安装失败。 |
| `--remove-legacy-ingress` | 从仍在运行 `ingress-nginx` 的集群中移除它。不加此标志时，安装会让 `ingress-nginx` 继续提供服务，并在它旁边安装 Traefik。只要集群中还有任何 Ingress 对象指向其类，就会拒绝执行：请先按[将现有安装迁移到 Traefik](./ingress-cutover.md)迁移每个实例。在本地集群上，Traefik 会在同一次应用中接管节点的 80 和 443 端口。 |
| `--backup-credentials-file <path>` | 用 JSON 文件描述已有对象存储，替代集群内存储，见[灾难恢复](./disaster-recovery.md)。 |
| `--backup-snapshot-class <class>` | 使用此 VolumeSnapshotClass 将每日基础备份改为 CSI 卷快照，每周仍写完整副本，恢复仍读取备份存储。类需已存在，设置 `deletionPolicy: Delete`，属于数据库卷驱动。`--no-cnpg` 或 `--compact --no-tls` 不提供备份，因此拒绝此标志。见[卷快照基础备份](#snapshot-base-backups)。 |
| `--database-node-selector <key>=<value>` | 数据库仅运行在有此标签的节点，可重复。适用于共享关系型存储和所有实例事件存储。见[数据库放置](#database-placement)。 |
| `--database-toleration <key>[=<value>][:<effect>]` | 允许数据库运行在具有此污点的节点，格式与 `kubectl taint` 相同，可重复。需 `--database-node-selector`。 |
| `--restore-rdb-from <archive>` | 灾难恢复：从备份桶内归档路径恢复共享关系型存储（未恢复过时为 `dc-rdb`），不初始化空库。仅**创建**时生效，已有存储时不移动数据，是重建而非修复操作。需备份插件，`--no-cnpg` 或 `--compact --no-tls` 时拒绝。见[恢复实例](./disaster-recovery.md#recover)。 |
| `--restore-rdb-at <timestamp>` | 在指定时间停止恢复，而非重放全部归档。用于错误迁移或误删除等被系统正常执行的数据破坏，必须选破坏之前的时间。需 `--restore-rdb-from` 和带显式偏移的 RFC 3339 时间（`2026-07-27T13:59:00Z`），否则 PostgreSQL 按恢复服务器时区解释，停止时间不同。 |
| `--max-connections <n>` | 关系型数据库连接预算，首次默认 `700`，重跑未指定时保留当前值。见[连接预算](#connection-budget)。运行实例存在时只能提高，不可降低。 |
| `--relational-store-max-wal-mib <n>` | 关系型存储 `max_wal_size` 软检查点目标，单位 MiB。省略则保留已记录的选择（首次安装：默认 1 GiB）；`0` 记录恢复默认值；正数至少为 `64`。应用前记录，失败后不带标志重试仍保留。根配置限制为存储容量的四分之一。性能规格不会自动设置。参见[关系型 WAL 调优](#relational-store-wal)。 |
| `--allow-legacy-db-removal` | [初始化过程](#what-it-does)所述一次性例外的关系型数据库部分。 |
| `--dry-run` | 打印行为，不改变内容、不创建集群。因此需读取集群的检查，尤其 `--ha` 节点容量检查，无法读取时报告未检查，不阻止演练。但可读集群若无法承载高可用，试运行也失败。可访问时，同样拒绝缺少集群本地状态的机器重安装、在运行实例下改变设置、不可用快照类，并使用相同错误消息；不可访问时说明未检查。 |
| `--yes` | 创建 kind 集群前不询问。 |
| `--skip-preflight` | 跳过环境检查。 |
| `--dev` | 笔记本本地便利选项，隐含 `--build --yes`。 |

### `--compact` {#--compact}

`--compact` 是安装时选择的小型集群预设。它组合现有调节选项，而不新增独立调优维度：

- 降低 JetStream 和 KV 各 stream 的容量上限，并相应缩小卷（JetStream 3Gi、关系 Postgres 2Gi、TimescaleDB 4Gi；保留 TLS 时备份存储为 20Gi）；
- 降低每个服务和 NATS 服务器的调度 **requests**（25m / 64Mi），使 Pod 能放入小节点。Limits 不变：降低内存 limit 会将压力变为 OOMKill，降低 CPU limit 会造成节流，两者都不会减少实际工作。`device-management`、`event-management`、`event-sources` 和 `device-state` 保留较高 CPU limit；默认安装的各服务独立 requests 被关闭，让所有服务采用较低 requests，参见[服务容量配置](#service-sizing)；
- 不安装占用最大的监控栈；
- 不安装 cert-manager，因为关闭 TLS 后不需要签发证书（保留 TLS 则保留 cert-manager，见下文），因此也不安装数据库备份插件。

它**不改变**运行哪些服务，仍由每个实例明确可见的 `--profile` 决定。Compact 集群拒绝比 `default` *更大*的配置，目前只有 `full`。公布的 compact 数据在 `default` 上测得，不能代表多运行六个服务（AI inference、出站连接器、MCP、Sparkplug B ingest、LwM2M ingest 和 `automation`）的实例。较小的 `telemetry` 和 `ingest-only` 被接受。

可以保留 TLS 和监控。`dcctl install` 显式传入 `--no-tls=false` 或 `--no-monitoring=false` 会被遵守，其他 compact 调节仍应用。保留 TLS 也保留负责签发证书的 cert-manager。没有安装 cert-manager 的集群，所有实例都不使用 TLS：`dcctl bootstrap` 默认启用 `--no-tls`，并拒绝 `--no-tls=false`。

:::note 为什么 `--compact --no-tls` 会移除备份插件
Barman Cloud 插件通过 cert-manager 签发自己的证书，因此移除 cert-manager 也移除插件。重新启用 TLS（`--no-tls=false`）会恢复两者。这需要**两个**安装标志：不带 `--compact` 的 `dcctl install --no-tls` 被拒绝；`dcctl bootstrap` 的 `--no-tls`，如下面的本地 URL 示例，只改变单个实例的访问方式。
:::

默认情况下，`install` 在 compact 集群上也会安装 CloudNativePG Operator，包括一个请求 100m/128Mi 的 Deployment 及其 CRD。如果集群已运行该 Operator，请使用 `--no-cnpg`。备份不是高可用功能，因此所有部署的存储层采用相同结构。关系存储和事件存储两个数据库都由 Operator 管理。

:::caution 卷大小限制可运行时间，并不限制数据容量
JetStream 卷大小由各 stream 预先保留的容量上限之和推导。两个数据库卷则不是。没有机制清理命令或告警表，`retentionDays` 默认为 `0`，即永远保留数据。需要长期运行的 compact 实例应设置保留窗口，不能依赖卷大小限制增长。
:::

:::caution 在创建第一个实例之前选择
将容量上限降低到 stream 或 KV 桶已有数据量以下，会静默成功，不截断任何数据，并拒绝写入，直到数据过期。因此，只要集群中存在实例，`dcctl install` 就拒绝修改这些设置：`--compact` 必须在任何实例运行前一次确定。
:::

:::tip 无须额外配置的本地 URL
`dcctl bootstrap local my-instance --build --host localhost --no-tls` 将控制台开放在 `http://localhost/`，无须修改 hosts 文件，也不会出现证书警告。
:::


:::tip 按主机名运行第二个本地实例
`localhost` 只能服务一个实例。要在其旁边再运行一个，请为每个实例使用 `localtest.me` 下各自的名称。这是一个公共域名，其下所有名称都解析到 `127.0.0.1`，同样无须修改 hosts 文件：

```bash
dcctl bootstrap local alpha --host alpha.localtest.me --no-tls
dcctl bootstrap local beta --host beta.localtest.me --no-tls
```

控制台随后位于 `http://alpha.localtest.me/` 和 `http://beta.localtest.me/`。该名称通过 DNS 解析，因此需要网络访问；离线时请改用 `*.localhost` 名称。
:::

### `--ha` {#ha}

`--ha` 在安装时选择，集群中每个实例都遵循。每个实例的消息代理运行为三节点 RAFT 集群，每节点一台服务器，**每个 JetStream stream 和 KV 桶都在其中复制**。实例能够在一个节点丢失后保留消息、设备会话和实时状态。

```bash
# 使用现有集群的上下文。集群至少要有三个节点，每个节点都能运行一个消息代理。
CTX=ha-cluster
dcctl install local --kube-context "$CTX" --ha
dcctl bootstrap local my-instance --kube-context "$CTX"
```

一个设置同时控制两部分，这是它的目的。消息代理规模属于基础设施（OpenTofu），各 stream 副本因子属于实例配置（Helm）。两种工具无法看到对方设置。只提高前者，就是此标志要避免的错误：三节点集群的所有 stream 仍为单副本，消耗三倍计算资源、报告三个健康 peer，却无法抵御节点丢失。

:::caution 只能容忍一个节点丢失
三台服务器需要多数提交，两台仍构成 quorum，一台不行。第二个节点丢失，包括另一个节点已停机时进行滚动节点升级，会停止写入，直到节点返回。维护时逐节点进行。容忍两个同时丢失需要五服务器集群，目前不支持该拓扑。
:::

**需要三个可调度节点，而不只是三个节点。** 服务器使用硬性 anti-affinity。如果不能每节点部署一个，多余 Pod 保持 `Pending`，而不共用节点；共置副本只增加成本，无法提供节点故障保护。`dcctl` 会统计可调度节点，在创建资源前拒绝不足的集群。本地 `kind` 需要三个 worker：kind 只在单节点集群移除控制平面 taint，因此一个控制平面加两个 worker 虽有三个节点，实际只有两个可用。

**`--ha` 还将 `event-management` 运行为两个 Pod。** 它负责存储每个事件。三节点服务池中，一个节点还运行入站事件 stream 的 NATS leader，其 CPU 消耗高于任何服务。测试时，scheduler 将唯一的 `event-management` Pod 与 `device-state` 放在该节点，CPU 达 94–95%；输入每秒 6,800 个事件时，单 Pod 在三分钟内存储速率降至每秒 6,592，成为首个落后阶段。第二个 Pod 让存储使用另一节点 CPU。两者偏好不同节点，但不保证。每个 Pod 独立填充批次，因此批次事件约减半，事件存储每事件事务数约翻倍；事件存储节点 CPU 保持低于 70%。[实测吞吐](#measured-throughput)中 v0.19.0 行的每秒 6,000 个事件，以及其后各行的每秒 10,000 个事件，均使用两个 Pod 测得。两个 Pod 合计请求 1.8 核 CPU，为单 Pod 两倍。每个 Pod 也有自己的事件存储连接，因此这些实例为平台保留 80 个连接，而非 40（参见[连接上限](../guides/sql-and-bi-access.md#connection-cap)）。`--compact --ha` 和不带 `--ha` 时，`event-management` 仍为一个 Pod。

#### `--ha` 下的数据库 {#ha-databases}

`--ha` 还将关系数据库运行为三个同步复制实例，客户端仍使用 `dc-postgresql` 主机名。Operator 维护该主机名，并在故障切换后指向新主节点，无须修改服务配置。

同步复制要求**三个**实例，而不是两个。每次提交需一个 standby 确认，仅两个实例时，任意一个丢失就会阻塞全部写入：以更好持久性换来比单节点更差的可用性。第三个实例让一个 standby 丢失后仍有确认副本。

事件存储同样复制到三个实例，但有意采用不同策略：**不会**在没有 standby 时一直阻塞写入。它退回异步复制，standby 返回后追赶。这个取舍适合事件存储，却不适合关系存储。事件在持久化前已由上游消息层可靠保存，因此故障切换损失的写入可重放；关系存储的审计日志没有这样的上游，所以选择阻塞。代价是事件存储恢复点受复制延迟限制，而非零数据损失。

`--ha` 只修改一个服务的副本数，即 `event-management`（两个 Pod，见上文）。其他服务仍为一个副本，单独并不能在节点丢失时继续运行。复制使恢复成为可能，但不负责执行恢复。

:::caution 阻塞的写入已经提交，并非被拒绝
这适用于会阻塞的关系存储。没有 standby 时，写入不失败，而是等待；数据行已在本地提交。客户端放弃并重试，若操作不幂等就会写入两次。`statement_timeout` **不能**限制此等待，因为它发生在提交之后，而非语句执行期间。
:::

#### 数据库主节点停止时 {#ha-database-failover}

删除 Pod、drain 节点或滚动更新配置时，数据库实例会停止。它先写 checkpoint，再停止接受新连接，给已连接客户端五秒离开。平台服务在运行期间一直保持数据库连接，等待更久只会延迟后续操作。五秒后，实例终止所有连接并关闭。正在执行的写入失败，由服务重试。

`--ha` 下，旧主节点停止后提升 standby，`dc-postgresql` 或 `dc-timescaledb-single` 指向它。测试中，新主节点在旧节点结束连接后 20–25 秒接受写入，即删除 Pod 后约半分钟。采用这些设置的数据库，配置滚动更新不再原地重启主节点：先重启 standby，将主角色切换到已更新 standby，再让旧主节点作为 standby 重启。测试中 switchover 约中断写入十秒。旧事件存储仍保留原地重启，直到 `dcctl upgrade` 应用实例基础设施（参见[升级应用哪些基础设施变更](./releases-and-upgrades.md#upgrade-infrastructure)），或按[发布说明](https://github.com/devicechain-io/devicechain/blob/v0.18.0/docs/docs/deployment/releases-and-upgrades.md#database-primary-failover-in-seconds)进行 patch。

单实例没有 standby 可提升，数据库在实例重启完成前不可用，写入等待。小数据库测试中，停止写入后约 15 秒恢复；需要重放更多预写日志时更久。

两种情况下，事件都由消息层保留到存储成功。每个事件最多投递五次，间隔一分钟，之后放弃并[记录为未投递](./observability.md#max-delivery-records)。因此，短于约四分钟的数据库中断不会留下未投递事件。事件存储做得更多：数据库不可用期间，它会把已取走的事件保持为未确认，并报告它们仍在处理中，因此等待不会耗尽这五次投递。

停止实例总共最多允许两分钟，之后强制停止并移除 Pod。最可能的原因是仍在向不可达备份存储复制最后的预写日志。已提交数据保留，但备份归档可能有缺口：时间点恢复可能无法到达缺口内时刻，且 `PostgresWALArchivingFailing` 已在触发。下一次基础备份之后的恢复点不受影响。主节点停止时正在运行的基础备份会被放弃，下次计划仍正常执行。

两分钟上限也覆盖数据库 Operator 的已知问题：实例正常关闭 PostgreSQL 后可能无法退出，日志以 `failed waiting for all runnables to end within grace period of 30s` 结束，Pod 保持 `Terminating`，但数据库已停止。数据没有问题，满两分钟后 Pod 被移除。尚未应用此上限的 Pod（设置引入前创建，或更早事件存储尚未通过升级或发布说明的 patch 更新）仍带三十分钟上限。[发布说明](https://github.com/devicechain-io/devicechain/blob/v0.18.0/docs/docs/deployment/releases-and-upgrades.md#database-primary-failover-in-seconds)说明如何识别并处理。

`--ha` 下，被降级的主节点（因 switchover 或故障）若两分钟内未关闭，也会突然停止。关系存储不会丢失数据，因为每次提交都等 standby 收到；事件存储在没有 standby 时不等待，因此该期间的提交仅存在于主节点，若 standby 追赶前替换主节点就会丢失。这就是上述恢复点取舍，突然停止是另一种触发方式。

#### 验证 {#verifying-it}

高可用是否成立取决于消息代理实际状态，应直接检查，而非只看渲染配置：

```bash
dcctl ha verify --instance my-instance
```

该命令读取实际消息代理，检查每个 stream、KV 桶和 durable consumer 都具有声明的副本因子，**所有 peer 都已追赶**，且三台服务器位于不同节点。任何条件不足都会非零退出，并打印检查对象，避免将空集合检查误认为有效通过。

stream leader 的分布与副本数量同样重要。每个设备事件都会让其经过的每个 stream 的 leader 服务器承担一次复制写入，因此一台服务器同时担任其中多个 stream 的 leader 时，会在其他服务器还很空闲时就成为消息代理的瓶颈：

```bash
dcctl ha leaders --instance my-instance
```

该命令报告哪台服务器担任捕获、入站和已解析 stream、消息代理的 MQTT 消息存储以及已解析 stream 的 consumer 的 leader。**PASS** 表示再平衡允许的任何 leader 迁移都无法让它们分布得更开。**FAIL** 会列出迁移，由 `dcctl broker rebalance my-instance` 执行。**UNSETTLED** 表示缺少某个 stream、leader 或已追赶的副本，暂时无法判断分布；请在 `dcctl ha verify` 通过后再次运行。捕获和入站 stream 以及 MQTT 消息存储永远不会迁移，因为在它们上切换 leader 可能丢失已向设备确认的消息。

#### 节点丢失和重新加入 {#ha-node-loss}

`--ha` 容忍一个节点丢失。外部可按以下顺序观察到：

- **消息代理数秒内选举新 leader。** 丢失节点领导的 stream 选出新 leader。测试中，消息代理连接位于幸存服务器的服务约十秒内恢复确认写入。正在进行的发布失败，HTTP 设备可能看到 `503`，应重试。没有 `Retry-After` 的 `503` 表示发布失败，但事件可能已存储；重试会存两次，除非携带 `altId` 和 `occurredTime`（参见[服务质量](../guides/connecting-a-device.md#quality-of-service)）。通过消息代理 service 的新连接可能间歇失败约 45 秒，直到服务器恢复，或 Kubernetes 判定节点丢失并停止路由到它。
- **连接到丢失服务器的服务约一分钟内重连。** 机器突然停止不会关闭连接，服务只有在服务器不响应后才发现。每十秒 ping 一次，连续三个间隔无响应（30 秒）后放弃；或一次写入十秒无进展后放弃，两者使死亡连接在 40 秒内被发现。随后重连耗时数秒；若 service 仍将部分连接路由到丢失服务器，则更久。期间服务既不能发布也不能接收。若为 `event-sources`，HTTP 接入被拒绝或超时，因此设备应重试 `503` 和超时。超时请求也可能已存储，同样应使用 `altId` 和 `occurredTime`。
- **Kubernetes 可能没有任何报告。** 机器在节点宽限期内（约 40–50 秒）重启，永远不会标记 `NotReady`，没有节点事件或 Kubernetes 告警记录丢失。安装 chart 告警后，`BrokerConnectionDiedSilently` 会报告；参见[静默死亡的消息代理连接](./observability.md#broker-connection-dead)。
- **事件处理可能暂停约一分钟。** 丢失服务器领导入站事件 stream 时，设备事件仍被接受，但解析可能停滞约一分钟，无错误提示，之后恢复处理积压。不会丢失数据，该分钟告警和存储事件延迟到达。
- **服务 Pod 约一分十五秒后迁移。** Kubernetes 先用约 40–50 秒判断节点丢失，然后各服务 Pod 等待 `nodeLossTolerationSeconds`（默认 30；`null` 恢复 Kubernetes 默认 300）后被驱逐并在其他节点启动。默认单副本时，位于丢失节点的服务此前不可用。`--ha` 的 `event-management` 有两个 Pod；若位于不同节点（scheduler 偏好但不保证），另一 Pod 持续存储事件。数据库实例和 Operator 同样为 30 秒。消息代理服务器不同，因为 Kubernetes 无法确认旧服务器停止时，不会在另一节点重建它，缩短等待没有收益。
- **丢失节点上的数据库主节点会切换。** Operator 发现主节点不可达后提升 standby，`dc-postgresql` 或 `dc-timescaledb-single` 指向它。比[主动停止主节点](#ha-database-failover)更久，因为没有明确停止通知。测试中，Operator 位于幸存节点时，新主节点在节点丢失约两分钟后可写，期间事件在消息层等待。
- **丢失节点上已驱逐的 Pod 保持 `Terminating`，直到节点返回。** Kubernetes 无法确认其停止，因此保留。不要强制删除不可达节点的 Pod：数据库或消息代理可能仍在故障另一侧运行，强制删除会让替代实例同时启动。如果机器永久消失，先确认已断电，再删除 Node 对象，Kubernetes 随后移除其 Pod。数据库节点返回后作为 standby 加入。
- **节点返回本身也有短暂扰动。** 被隔离的消息代理服务器一直自行选举，重新加入时，其他服务器 stream 和 consumer 再次选举 leader。节点返回约 45 秒后，JetStream 可能数秒返回“temporarily unavailable”，HTTP 接入在窗口内拒绝部分发布，已有事件可能延迟处理最多一分钟。不会丢失数据，服务自行重新连接。

应像规划节点丢失一样规划其返回。在 `dcctl ha verify` 再次通过之前，不要让第二个节点停机。之后运行 `dcctl ha leaders`：leader 会停留在选举结束时的位置，因此返回的服务器在有人迁移 leader 之前不担任任何 leader，出现 FAIL 时用 `dcctl broker rebalance` 纠正。

#### 维护数据库节点 {#ha-database-node-maintenance}

`--ha` 下，每个数据库运行三个实例，且同一数据库不会将两个实例放在一个节点。如果集群恰好有三个可供数据库使用的节点（[为数据库划分专用节点](#database-placement)时即三个数据库节点），每个节点都运行每个数据库的一个实例。下面介绍 cordon 一个节点、执行维护、再 uncordon 同一节点的流程，例如操作系统补丁或重启：

- **节点上的主节点会切换到 standby。** 一旦 cordon，数据库 Operator 就开始将主节点切换到其他节点的 standby，drain 可在过程中驱逐旧主节点。该数据库写入在 switchover 期间暂停（参见[数据库主节点停止时](#ha-database-failover)），服务会重试。测试中，cordon 后约十秒新主节点就位。
- **被驱逐实例等待原节点返回。** 其他节点已各有同一数据库实例，因此每个数据库被驱逐的实例保持 `Pending`，直到节点 uncordon。节点离开期间，每个数据库以三个实例中的两个运行，这是预期状态，无须修复。
- **期间不要让任何数据库再失去一个实例。** 如果关系存储丢失剩余 standby，所有写入等待（参见 [`--ha` 下的数据库](#ha-databases)）。如果实例事件存储丢失 standby，会继续运行但不复制，此时恢复点受复制延迟限制。尽快完成维护，节点返回前不要让其他组件停机。
- **维护完成后 uncordon。** 等待的实例会在原节点重新启动，并以 standby 加入。测试中，节点离开不足一分钟时，uncordon 后 45 秒内每个数据库恢复三个就绪实例。没有测试替换节点而非原节点返回的情况，例如托管节点池升级；等待实例只有在卷能随其迁移的位置才能启动。

如果数据库与实例其他组件共用节点（未配置[数据库放置](#database-placement)），drain 还会停止该节点的消息代理服务器和服务 Pod，消息代理也保持 `Pending` 直到 uncordon。请将其视为计划内的[节点丢失](#ha-node-loss)，一次一个节点。

Drain 下一个节点前，确认每个数据库都已恢复完整实例数：

```bash
kubectl get clusters.postgresql.cnpg.io -A
```

每个数据库的 `READY` 应为 3。如果节点上有消息代理服务器，还要像[节点丢失](#ha-node-loss)之后一样，为实例运行 `dcctl ha verify`。

实例所需节点仍 cordon 时，重复 `dcctl install` 或新的 `dcctl bootstrap` 会被拒绝，因为 cordon 节点不计入它们检查的可用节点（参见[数据库放置](#database-placement)）。请先完成维护。

没有 `--ha` 时，每个数据库只有一个实例，没有 standby 可切换。Drain 不会被阻止：实例停止，数据库不可用，直到能重新启动。如果卷绑定到该节点，如本地 kind，则必须等节点 uncordon。

#### 数据库主节点的位置 {#ha-database-primaries}

每个数据库优先选择没有其他 DeviceChain 数据库主节点的节点。在三个 8 vCPU 节点测试中，关系存储和事件存储主节点共置时，该节点 CPU 为 94–98%，另两个为 45–51%。

- **这是偏好，不是硬性要求。** 节点更少的集群仍能调度每个数据库实例。例外是带 `CrossNamespacePodAffinity` scope 的 `ResourceQuota`：它拒绝放置规则跨命名空间的 Pod，无论规则是偏好还是要求，因此会在禁止此行为的命名空间拒绝数据库 Pod。API server 的 quota admission 配置也可在没有匹配 quota 时，对所有命名空间施加同一限制，参见[发布说明](https://github.com/devicechain-io/devicechain/blob/v0.19.0/docs/docs/deployment/releases-and-upgrades.md#v0190-primary-spread)。
- **只在数据库 Pod 调度时应用。** 三节点 `--ha` 中，每个节点已有各数据库一个实例，因此实际主要决定一件事：创建实例事件存储时，首个主节点选择不运行关系存储主节点的节点。[故障切换](#ha-database-failover)、switchover 或数据库滚动更新结束时的 switchover，仍可能让两个主节点共置；偏好不会自动迁回。
- **此偏好引入前创建的事件存储，在实例升级时获得它。** 升级前，其 Pod 既没有其他数据库查找的标签，也没有偏好。`dcctl upgrade` 应用实例事件存储（参见[升级应用哪些基础设施变更](./releases-and-upgrades.md#upgrade-infrastructure)）并添加两者。标签无需重启即可到达运行中的 Pod；偏好改变 Pod spec，因此实例会重启一次：`--ha` 下先 standby，再 switchover；单实例则直接重启，事件在接入 stream 等待。使用 `--skip-infrastructure` 会让事件存储继续缺少两者，直到不带该标志升级。获得偏好并不迁移主节点：`--ha` 的重启结束时切换到已调度 standby，因此之后仍可能共置。请检查并按下述方式迁移一个。

查看主节点位置：

```bash
kubectl get pods -A -l cnpg.io/instanceRole=primary -o wide
```

如果两个主节点共用节点，请将一个数据库切换到另一节点的 standby。使用 CloudNativePG `kubectl` 插件：

```bash
kubectl cnpg promote dc-rdb dc-rdb-2 -n dc-system
```

或者不使用插件：

```bash
kubectl -n dc-system patch cluster dc-rdb --subresource=status --type=merge \
  -p '{"status":{"targetPrimary":"dc-rdb-2"}}'
```

选择第一个命令显示没有主节点的节点上的 standby。Switchover 短暂中断写入（参见[数据库主节点停止时](#ha-database-failover)），服务会重试。单实例没有 standby 可切换。

### 数据库放置 {#database-placement}

默认数据库运行在 Kubernetes 选择的节点。集群有数据库专用节点时，`dcctl install` 可将数据库放到这些节点：

```bash
dcctl install local --kube-context "$CTX" --ha \
  --database-node-selector example.com/role=database \
  --database-toleration dedicated=database:NoSchedule
```

- `--database-node-selector key=value` 只允许数据库运行在带该标签的节点，可重复使用以要求多个标签。
- `--database-toleration` 允许进入带 taint 的节点，语法与 `kubectl taint` 相同：`dedicated=database:NoSchedule` 容忍该值的 taint，`dedicated:NoSchedule` 容忍任意值。必须配合 `--database-node-selector`，因为 toleration 只是允许使用节点，不负责选择节点。

仅标签可限制数据库位置，却不能阻止其他组件进入。只有 taint 能做到，因此数据库专用池通常同时带两者。

**放置哪些组件。** 共享关系存储，以及集群中每个 bootstrap 实例的事件存储。`dcctl bootstrap` 没有放置标志，遵循 install。NATS、备份对象存储、监控栈和服务不应用此放置。NATS 不设置 toleration，因此数据库节点带 taint 时运行在其他节点。这是有意设计：负载下 NATS 服务器使用超过一核 CPU，`--ha` 的三台服务器运行在不同节点；若放入三节点数据库池，其中一台必然与最忙的数据库 Pod——事件存储主节点——共置。

**检查哪些条件。**

- 创建任何资源前，`install` 会拒绝节点无法满足的放置：每数据库每节点一个实例，因此可用节点数至少等于实例数（`--ha` 为三个，否则一个）。可用节点必须带所有要求标签、未 cordon，且所有 `NoSchedule` 或 `NoExecute` taint 均被容忍。提示列出发现的节点及各自不符合的原因。`bootstrap` 为每实例再次检查，因为安装后可能发生 drain、标签修改或 taint 修改。
- 应用时按各数据库实际实例数检查同一节点数量，在创建或修改数据库之前拒绝不足配置。
- 放置检查不会直接检查节点的 `Ready` 状态。如果维护期间符合条件的节点数量不足，`install` 和 `bootstrap` 会拒绝该放置方案。请在升级完成后重试。节点离线期间数据库的行为参见[维护数据库节点](#ha-database-node-maintenance)。
- 两个数据库主节点仍在所选节点中[偏好不同节点](#ha-database-primaries)；只选一个节点时则共用它。

查看数据库运行位置：

```bash
kubectl get pods -A -l cnpg.io/cluster -o wide
```

**修改放置。** 这是 install 设置，和其他设置一样，只要集群中有实例运行就拒绝修改（参见[重复运行 install](#re-running-install)）。包括在原本使用这些标志的集群上，不带标志重复运行 `install`。请在首次安装时确定：数据库卷保留创建位置，绑定到一个节点或可用区的存储不能随实例迁移到其他位置。

没有实例运行时，不会拒绝变更，但仍可能让关系存储停机。关系存储比所有实例存活更久，使用不同放置重复运行会将其 Pod 移到新节点。如果卷绑定原节点（kind 的 local-path 存储）或新选择之外的可用区，Pod 保持 `Pending`，存储不会恢复。`dcctl` 只统计匹配节点，不检查已有卷位置。只有存储能随之迁移，或能够接受重建存储时，才修改放置。

### 服务容量配置 {#service-sizing}

每个后端服务请求 128Mi 内存，上限 256Mi，但 `device-management` 的上限为 768Mi，`event-processing` 的上限为 384Mi，任一[事件信封](./releases-and-upgrades.md#event-envelopes)设置开启时为 768Mi（两者都是下限：更高的顶层 `resources.limits.memory`，或该服务自己设置的上限，按原值使用）。CPU 按各服务测量结果配置：

| 服务 | CPU 请求 | CPU 上限 |
| --- | --- | --- |
| `device-management` | 450m | 2 核 |
| `event-management` | 900m | 2 核 |
| `device-state` | 950m | 2 核 |
| `event-sources` | 1 核 | 2 核 |
| `event-processing` | 400m | 1 核 |
| 其他所有后端服务 | 100m | 500m |

每个 NATS 服务器请求 500m CPU 和 768Mi 内存，内存上限 4Gi，无 CPU 上限；详见[消息代理](#broker-sizing)。

[`--compact`](#--compact) 下，每个后端服务和 NATS 服务器改为请求 25m CPU、64Mi 内存，上限不变。控制台单独配置。

上表中设有各自 CPU 上限的五个服务，还以 `GOGC=400` 运行 Go 垃圾回收器，并把软内存上限（`GOMEMLIMIT`）设为该服务自身内存上限的 75%。在每秒 6,000 个事件时，这使每个事件的 CPU 开销降低 4% 至 18%（`device-management` 和 `event-management` 为 18%），因为回收器运行次数减少到原来的四分之一至十三分之一。软上限让较大的堆留在容器之内：它使回收器更努力地工作，而不是让堆越过上限。`event-processing` 因此有 384Mi，因为该次测试中它的工作集达到 256Mi 中的 174 MiB。把 `functionalAreas.<服务>.gogc` 和 `functionalAreas.<服务>.goMemLimitPercent` 设为 `0`，可对单个服务关闭其中任一项。

**按设备规模和事件速率配置内存。** 有两个上限取决于部署本身，而不只是默认值。这些数字是对 Google Kubernetes Engine 测试结果的拟合，只是近似值；请在其基础上至少留出一半的余量。

- **`device-management`：按设备规模。** 每个副本都缓存整个设备群，因此堆随设备数量增长，而不是随事件速率，它的缓存也是如此。缓存上限 `inMemoryCache.perDeviceCacheMiB` 默认为 80 MiB；原为 24，只容纳 8,000 至 10,000 台设备（按令牌缓存中一台设备占 2.5 至 3.1 KB），因此 12,000 至 20,000 台设备的设备群会让缓存循环淘汰，每事件的 CPU 成本最高达四倍。请把该上限设为每 1,000 台按令牌解析的设备 4 MiB，把内存上限设为 2 × (3 × `perDeviceCacheMiB` + `credentialCacheMiB` + 36 + 60) MiB，其中 36 是两个小缓存，60 是服务的其余部分。默认的 768Mi 就是默认上限（80 和 32）下的这条规则：可容纳 20,000 台设备并留有四分之一余量，且所有缓存写满时软上限仍是在用量的 1.5 倍。60,000 台按令牌解析的设备，请将 `perDeviceCacheMiB` 设为 240，内存上限设为 1.7Gi。旧上限写满时，8,000 至 20,000 台设备的 Go 堆为 206 至 243 MiB。通过 `functionalAreas.device-management.resources.limits.memory` 设置内存上限，缓存设置见[键值缓存](./observability.md#kv-caches)。
- **开启事件信封的 `event-processing`：按事件速率。** 重复防护保存约十分钟内已应用的每个事件的标识。常驻内存在每秒 4,500 至 6,000 个事件时为 265 至 269 MiB，在每秒 12,000 个事件时为 388 MiB（设置关闭时为 68 至 85 MiB）：约 150 MiB 加每每秒 1,000 个事件 22 MiB。把上限设为该值的 1.5 倍。默认的 768Mi 是固定下限，不随速率增长。它可从容覆盖约每秒 12,000 个事件：每秒 8,000、12,000、16,000 和 20,000 个事件时，Go 堆为 441、488、511 和 516 MiB（常驻 500 至 571 MiB），而软上限为 576 MiB，因此从约每秒 16,000 个事件持续起，Pod 会在软上限处回收。**开启信封且每秒 16,000 个事件或更高时，请设为约 1Gi。** 防护保存的是速率乘以十分钟，所以逐步升高达到的速率读数会高于从空闲直接达到的同一速率。通过 `functionalAreas.event-processing.resources.limits.memory` 设置。两个设置都关闭时，384Mi 不变。

只在有富余内存的节点上调高上限：请求仍为 128Mi，调度器不会为差额预留内存，Pod 在已满的节点上增长到上限时会被驱逐或终止。

前四个服务负责每事件的接收、解析、存储及合并到设备实时状态。`event-processing` 对每个事件执行检测，其上限为测量用量的两倍，见下文。前四个服务的上限针对租户默认每秒 1000 个读数的实时设备流量、每消息一个读数，以及默认安装提高事件持久化参数前持续约每秒 4,000 个事件的处理量配置，见[实测吞吐量](#measured-throughput)。

- **请求来自每秒 6,000 个事件时的用量。** 请求只是调度器在节点上为 Pod 预留的 CPU，用于决定放置位置。上述数值为各服务在每秒 6,000 个事件时的实测用量向上取整。该速率是 v0.19.0 发布候选版本作为默认高可用安装持续达到的速率：三个 4-vCPU 数据库节点及三个 4-vCPU 服务节点，`event-management` 两个 Pod，Pod 放置由调度器决定，解析、存储及实时状态都能跟上，见[实测吞吐量](#measured-throughput)。`device-management` 的数值在 v0.22.0 之前的开发构建上以该速率重新测量（其每事件开销已下降）：约 0.43 核，向上取整为 450m。`event-processing` 例外，其请求来自 1 核上限、提供每秒 6,800 个事件时的用量。发布候选版本中，400m 请求和 1 核上限可跟上每秒 6,000 个事件（积压峰值低于 1,000），从提供每秒 7,600 个事件起开始落后；它不在[实测吞吐量](#measured-throughput)的恰好存储一次检查范围。此前较小请求（[实测吞吐量](#measured-throughput)中被后续结果替代的一行）仅为此速率用量的 15% 至 66%，使调度器将繁忙服务放在一起：每秒 6,000 个事件时两个服务节点约 80% CPU，第三个约 55%。内存仍为 128Mi：所有样本直至提供每秒 9,200 个事件，事件路径服务均未超过 51Mi。请求按 Pod 计算，两个副本请求两倍资源。`--ha` 下 `event-management` 两个 Pod 合计请求 1.8 核，见 [`--ha`](#ha)。每个 Pod 保留由单 Pod 承担全部工作时测量的请求，因此预留高于两个 Pod 的总实际用量。
- **上限不预留资源。** Kubernetes 按请求调度，提高上限不要求节点额外容量，只允许繁忙服务使用节点空闲 CPU。`--compact` 降低请求，保留上限。
- **降低 CPU 上限限制吞吐量，不节省预留容量。** 四节点高可用 kind 集群中，500m 上限下 `device-management` 最多解析约每秒 720 个事件，几乎每个调度周期都被限流，额外事件留在入站流等待。不受上限限制时测得其每事件最多使用 0.96 毫核 CPU，`event-management` 每存储事件最多 0.53 毫核，因此默认摄取上限约需一核和半核。CPU 上限按短周期执行，突发远先于平均值触及上限，所以各上限为此需求的两倍。三节点云集群中，500m 下 `event-sources` 在每秒 4,000 个事件时 84% 调度周期被限流，响应变慢使设备发送速度止于约每秒 4,300 个事件；`device-state` 最多合并约每秒 2,300 个事件，实时设备视图落后数分钟。不受上限限制时，两者每事件用量分别为 0.14、0.37 毫核，因此每秒 4,000 个事件约需半核和一核半。
- **检测最多使用一核。** `event-processing` 以单个分区检查所有事件与检测规则。此前 500m 上限下，三节点云集群每秒 6,000 个事件时约 5% 调度周期被限流，并发生积压，两次十分钟运行峰值约 41,000 和 93,000 个事件。发布候选版本采用 1 核上限、400m 请求，可跟上每秒 6,000 个事件，积压峰值低于 1,000；从提供每秒 7,600 个事件起落后，此时未被 CPU 上限限制。检测不在[实测吞吐量](#measured-throughput)的恰好存储一次检查范围，其上限为 1 核。
- **最繁忙服务避开事件存储主实例。** 默认 CloudNativePG 安装下，`device-management`、`event-management`、`event-sources` 优先选择不运行本实例事件存储主实例的节点，因为它是安装中最繁忙的单个进程。这只是偏好，节点少于繁忙服务数时仍可调度。只在 Pod 调度时生效，数据库故障切换不迁移现有 Pod。下述调优设置中，将 `event-management` 移出该节点使持续速率从约每秒 4,750 提高至 5,600 个事件；默认设置下影响未测量。单服务可通过 `functionalAreas.<service>.avoidEventStorePrimary: false` 关闭。
- **五个事件路径服务分散到节点。** `device-management`、`event-management`、`device-state`、`event-sources`、`event-processing` 优先选择运行这五个服务较少的节点，三个节点上通常每节点最多两个。这是调度器综合权衡的偏好，不保证；节点较少时仍调度，空闲 CPU 较多的节点可能胜出。现有 Pod 不会迁移。NATS 自行选举流领导者，因此服务仍可能与最繁忙 NATS 服务器同节点。服务有自己的分散策略后，不再采用集群默认的同服务副本跨节点、跨可用区分散；默认单副本无区别。多副本仍优先避开已有本服务 Pod 的节点，但不再优先不同可用区。高可用下 `event-management` 两个 Pod，也受此影响。单服务用 `functionalAreas.<service>.eventPathSpread: false` 关闭。
- **两个数据库主实例优先不同节点。** 测试中同时运行关系型与事件存储主实例的节点 CPU 达 94% 至 98%，其他节点约一半。详见[数据库主实例位置](#ha-database-primaries)，包括故障切换或升级后的检查。
- **更大流量需要更多资源。** 多租户各自达到上限、每消息携带多个读数，或租户追赶时[获准超过上限](../concepts/governance.md#ingest-above-ceiling)，均超过此配置目标。可增加水平扩展的 `device-management` 的 `replicas`；副本增加会稍微扩大单设备事件乱序，见[检测引擎配置](./detection-engine.md#configuration)的 `watermarkLatenessSeconds`。也可提高单个服务上限：

  ```yaml
  functionalAreas:
    device-management:
      resources:
        limits:
          cpu: "4"
  ```

  服务 CPU 和内存有三层来源，逐键由后者覆盖前者：顶层 `resources`、服务实测 CPU 请求 `functionalAreas.<service>.measuredRequests`、服务自己的 `functionalAreas.<service>.resources`。只需设置不同项。节点争用时要保证 CPU，也应提高服务自身 `resources` 中的请求。请求高于上限时 chart 渲染拒绝执行，并指出两个值的来源。

  事件路径服务自身 CPU 上限及请求也如此设置，因此顶层 `resources` 不覆盖它们。顶层 4 核上限会给其他所有后端服务 4 核，但五个服务仍保留自身 2 核上限（`event-processing` 为 1 核）；顶层 `requests.cpu` 不影响这五个。应按上例在 `functionalAreas` 设置。仅 chart 安装可用 `useMeasuredRequests: false` 关闭实测请求，使顶层请求适用于所有服务，这也是 `--compact` 的行为。

容器指标 `container_cpu_cfs_throttled_periods_total` 可判断服务是否被 CPU 上限限流。

#### 消息代理 {#broker-sizing}

如果提供 `nats_login_password_bcrypts`，或为已准备的 MQTT 5 预览消息代理登录提供哈希，请给出完整的 bcrypt 字符串：`$2a$`、`$2b$` 或 `$2y$`，成本为 `04` 到 `31`，最后一个 `$` 之后为 bcrypt 字母表中的 53 个字符。`dcctl` 生成的哈希已满足要求。如果提供的哈希未通过验证，请先对现有登录密码重新计算哈希，再重试安装或升级。

每个 NATS 服务器请求 500m CPU、768Mi 内存，内存上限 4Gi。Go 运行时软内存限制 `GOMEMLIMIT` 为该上限的 80%，使其在内核终止之前加强垃圾回收。此前无请求和上限，节点内存紧张时最先被驱逐。

- **内存来自测量。** 发布基准中，直至提供每秒 9,200 个事件，当时的 2Gi 上限下服务器驻留内存均未超过约 830 MiB，工作集约 1.3 GiB，没有因内存被终止。768Mi 请求低于峰值，只影响放置，上限才会终止进程。测量是稳定摄取，未覆盖服务器重新加入集群或节点丢失后追赶大量积压。若 `kubectl describe pod` 出现 `OOMKilled`，应提高上限。
- **重复检测占用的内存与持续摄取量成正比，并决定了上限。** 为使重新投递的事件只存储一次，每个服务器都会记住最近 10 分钟内发布到入站事件流和已解析事件流的每个事件的消息 id。每个 id 在每个服务器上约占 120 字节，因此每秒持续摄取 E 个事件约占 E × 1,200 s × 120 字节：每秒 1,000 个事件约 145 MB，6,000 个约 860 MB，10,000 个约 1.4 GB。检测及其触发的动作另有占用：每秒 1,000 次检测约 420 MB。加上上文测得的 830 MiB，每秒 10,000 个事件时每个服务器约需 2.6 GiB，因此上限为 4Gi，使其比 80% 软上限低 15%。达到该值需要 10 分钟的稳定摄取。若将 `nats_memory_limit` 设为低于 4Gi，可持续的速率需按比例降低。
- **默认的 4Gi 在约每秒 12,000 个事件时到达软上限，而处于软上限是变慢，不是致命。** 在一台开启窗口的服务器上测得，每秒持续 8,000、12,000、16,000 和 20,000 个事件时，工作集为 1.9、3.0、3.8 和 4.8 GiB（约每 1,000 个事件 0.24 GiB），而软上限为 3.2 GiB。处于软上限的服务器不会被终止：它持续回收，耗费代理 CPU 和确认时间，却没有重启可查。每秒 12,000 个事件时，第 99 百分位确认时间在 4Gi 下为 101 ms，在 20Gi 下为 25 ms，代理每事件 CPU 少用 9%。因此，当某台服务器的 `container_memory_working_set_bytes` 与其上限的 80% 相差不到 10% 时就应调高 `nats_memory_limit`，而不只是在 `OOMKilled` 之后。按设计速率设定时，每每秒 1,000 个事件取 0.35 GiB（工作集、15% 余量，再除以 80% 软上限）并向上取整：每秒 8,000 个为 3Gi，12,000 个为 5Gi，16,000 个为 6Gi，20,000 个为 7Gi。这是在不带 `--ha` 的实例的一台服务器上测得的，集群中的服务器未重新测量。上限不预留任何资源，因此工作集增长到该处时节点必须有足够空间。
- **超过约 8 分钟的重启可能使事件存储两次。** 这 10 分钟覆盖消费者运行期间的所有重新投递，也覆盖 `event-sources` 或 `device-management` 的 pod 终止后约 8 分钟内恢复的情况。若恢复更久，该 pod 处理中的事件（至多其发布窗口）会再次存储。为避免这种情况，请以 2 个或更多副本运行 `event-sources` 和 `device-management`，存活的 pod 会在约一分钟后接手。若代理已存储某次发布但丢失了其确认，随后又在超过约 8 分钟内持续发布失败，效果相同，此时增加副本也无济于事。
- **CPU 请求低于负载下用量。** 每秒 6,000 个事件时三个服务器合计约 4.4 核，入站事件流领导者占 1.6 至 1.8 核。三节点高可用下每节点恰一个服务器，请求不改变放置，但使服务器不属于最先驱逐类别，并在繁忙节点获得 CPU 份额。请求完整用量会从三节点集群预留超过 4 核，却不移动任何服务器。非高可用下单服务器承载全部事件，未测量其用量，500m 低估需求。不设置 CPU 上限，因为所有事件经过代理，上限会同时拖慢所有服务。
- **每节点需容纳一个服务器。** 高可用下三服务器必须位于不同节点。若某节点无法再容纳 500m、768Mi，该服务器保持 `Pending`，初始化最多等待 15 分钟后失败。`kubectl get pods -n <instance namespace>` 显示状态，`kubectl describe pod` 说明原因。
- **现有实例升级时获得此配置。** `dcctl upgrade` 应用实例代理配置，早期版本实例升级后获得这些请求和上限，服务器重启生效，高可用下逐个重启。详见[升级应用哪些基础设施配置](./releases-and-upgrades.md#upgrade-infrastructure)。
- 更改时，在实例 OpenTofu 状态目录（`~/.devicechain/instances/<instance>/infra/instance/`）内的 `terraform.tfvars` 中设置 `nats_cpu_request`、`nats_memory_request`、`nats_memory_limit`。每次实例 `dcctl` 应用，包括升级，均读取文件。内存单位为 `Mi` 或 `Gi`。`--compact` 实例每次应用由 dcctl 自行传入两个请求，覆盖文件，所以此时仅 `nats_memory_limit` 可用文件修改。

#### 代理服务器之间的压缩 {#route-compression}

集群代理（`--ha`）的各服务器通过彼此之间的连接（称为路由）相互复制每个已存储的事件。`nats_route_compression` 压缩这部分流量。**集群代理默认使用 `s2_fast`。** 单个服务器没有路由，因此没有可压缩的流量。

- **取值为 `off`、`s2_fast`、`s2_better`、`s2_best` 和 `s2_auto`。** 其他任何值，包括这些值的其他写法，在应用实例时都会被拒绝。不设置该变量时，带 `--ha` 为 `s2_fast`，不带则为 `off`。显式设置的值（包括 `off`）始终优先于该默认值。`off` 不向代理配置添加任何内容，所有路由都不压缩。
- **建议使用 `s2_fast`。** `s2_better` 和 `s2_best` 消耗更多 CPU 以换取更小的消息。`s2_auto` 根据每条路由的往返时间选择级别，低于 10 ms 时不压缩，同一可用区内的所有路由都属于这种情况，因此在单可用区集群上不起作用。
- **只影响代理服务器之间的流量。** 设备和服务的连接不压缩，代理写入磁盘的数据也不压缩。
- **实测效果。** 在三节点 Google Kubernetes Engine 集群上、代理开启 TLS、提供 18,000 事件/秒时，`s2_fast` 使每个事件在代理服务器之间的流量减少 60%，代理 Pod 的网络流量减少 37%。压缩使每个代理服务器多消耗 2.6% 至 2.9% 的 CPU，而经 TLS 写出的数据减少所节省的更多：代理每个事件的总 CPU 约降低 4%。吞吐量约提高 5%，处于该测量的运行间波动范围内，因此可依赖的是字节和 CPU 的节省，而非吞吐量。
- **升级带 `--ha` 的实例**到采用此默认值的版本时，除非已设置该变量，代理服务器会逐个重启一次以开启压缩。重启期间，新旧设置的服务器按每条连接协商：尚未重启的服务器会跟随请求压缩的对端。
- **关闭方法**：在实例 OpenTofu 状态目录（`~/.devicechain/instances/<instance>/infra/instance/`）内的 `terraform.tfvars` 中设置 `nats_route_compression = "off"`，然后运行 `dcctl upgrade`。删除该行不会关闭压缩，而是恢复默认值。同一文件也可设置其他模式。每次更改都会使代理服务器逐个重启。
- **不带 `--ha` 的代理会拒绝 `off` 以外的模式。** 单个服务器没有路由，该设置不会起任何作用。
- **检查方法**：读取代理监控端口 8222 上的 `/routez`，每条路由的 `compression` 字段显示正在使用的模式。其中的字节计数统计的是压缩前的消息，因此看不出节省量；代理 Pod 的网络字节数可以体现。

#### 实测吞吐量 {#measured-throughput}

公布的吞吐量数据以每个文本（`STRING`）读数值不超过 1 KiB（1,024 字节）为前提。
这是容量规划的适用范围；平台仍接受并存储现有单值上限内的更长文本，该上限保持不变。
持续发送较大的文本值会减慢 `device-state` 的最新状态投影，降低部署可持续达到的吞吐量。
请按此类工作负载规划容量，或避免在高频读数中使用长文本。

:::note 以下数据均在故障关闭确认关闭时测得
下表各行均在[MQTT 故障关闭确认](./observability.md#mqtt-fail-closed)关闭（默认值）的情况下测得。若不启用它，持续的 MQTT 过载一旦超出捕获流的余量，就会丢弃代理已经确认过的最旧事件。这是[已接受的缺口](../concepts/security-model.md#accepted-gaps)之一。在 `dcctl bootstrap` 或 `dcctl upgrade` 上使用 `--mqtt-fail-closed` 可以消除它，代价是摄入上限更低，因此请把实例的规模定在该上限之下。
:::

| 版本 | 集群 | 设置 | 持续速率 | 结果 |
| --- | --- | --- | --- | --- |
| v0.18.0 | Google Kubernetes Engine，3 × n2-standard-8（每个 8 vCPU），SSD 持久盘，`--ha` | v0.18.0 发布时默认值，尚未采用上述容量配置 | 约 3,800 事件/秒 | 两次十分钟测试各提供 4,000 事件/秒，均存储 2,399,000 个事件，与接受数量相同，仅比较总数而非逐事件。一轮最慢阶段保持输入的 96.5%（解析每秒 3,858），另一轮 98%。实时状态受当时 `device-state` 500m 上限影响，只能跟上约 2,300 事件/秒。 |
| v0.18.0 | 同上 | 调优，见下文 | 约 5,600 事件/秒 | 180 秒测试，提供 5,600 事件/秒时每阶段至少保持输入的 98.9%，积压 3 秒内清空，存储数与接受数相同，仅比较总数。实时状态跟得上。 |
| v0.18.0 之后、持久化默认值修改之前 | 同上 | 上述容量配置，`event-management` 的 `persistence.writers: 5`、`persistence.maxBatch: 32` | 约 3,900 事件/秒 | 两次十分钟测试各提供 4,000 事件/秒，均存储 2,400,000 个事件，与接受数量相同，仅比较总数。存储最慢，为输入的 96.7% 和 95.7%。实时状态延迟保持在约 40 秒内。 |
| v0.18.0 之后 | 同上 | 调优：`event-management` 的 `persistence.writers: 10`、`persistence.maxBatch: 64`，见下文 | 约 6,000 事件/秒 | 180 秒测试，提供 6,000 事件/秒时每阶段至少保持输入的 98%，积压 5 秒内清空，存储数等于接受数，仅比较总数。持续五分钟时存储保持 96%，因此持续值约 5,800 至 6,000。 |
| v0.18.0 之后 | Google Kubernetes Engine，3 × n2-standard-4 数据库节点（有污点，仅数据库）和 3 × n2-highcpu-4 服务节点，SSD 持久盘，`--ha` | 上述请求修改前的默认值（`device-management` 500m，`event-management`、`device-state` 400m，`event-sources` 150m，`event-processing` 100m），采用当前事件持久化默认值 | 约 6,000 事件/秒 | 已被下一行采用当前请求及默认卷大小的结果替代。两次十分钟测试各提供 6,000 事件/秒，均存储 3,600,000 个事件，与接受数量相同，仅比较总数。解析、存储及实时状态均保持至少 99.7%，积压十秒内清空。检测积压峰值约 93,000。事件存储和备份卷小于默认值。上述请求来自这些测量。 |
| v0.19.0 发布候选版本 | Google Kubernetes Engine（`us-east4-b`），3 × n2-standard-4 数据库节点（16 GB，有污点，仅数据库）和 3 × n2-custom-4-8192 服务节点（4 vCPU、8 GB），标准持久启动盘，`--ha`，默认卷大小 | 上述默认值，`event-management` 两个 Pod（高可用默认），Go 性能分析启用但空闲 | 6,000 事件/秒 | 两次十分钟测试各提供 6,000 事件/秒，实际接受 5,997 事件/秒，3,600,000 个已接受事件全部恰好存储一次。按每事件设备和发生时间逐一检查，无丢失、重复或意外事件。解析、存储及实时状态均跟得上，积压约两秒清空。该检查不覆盖的检测也跟得上，积压峰值低于 1,000，从提供 7,600 事件/秒起落后。 |
| v0.22.0 之前的开发构建（`46a616c2`） | 同上 | 该构建的默认值，`event-management` 两个 Pod，Go 性能分析启用，放置固定（见下文） | 10,000 事件/秒 | 一次十分钟测试，提供 10,000 事件/秒：解析、存储及实时状态各保持每秒 9,999 至 10,003 个事件，约 600 万个已接受事件经逐事件检查均恰好存储一次，无丢失、重复或意外事件。积压约 7 秒清空。在提供 11,600 事件/秒及以上的三分钟测试中，解析保持约每秒 11,100 至 11,400，实时状态最先落后，约每秒 10,000。 |
| v0.22.0 之前的开发构建（`65b580d9`） | 同上 | 同上一行，另将每个消费者的 leader 固定在一个代理服务器上 | 10,000 事件/秒 | 一次十分钟测试，提供 10,000 事件/秒：各阶段保持每秒 9,953 至 9,990 个事件，约 600 万个已接受事件经逐事件检查均恰好存储一次。积压约 6 秒清空。三分钟测试中，单个 `device-management` 副本最多解析约每秒 10,300 个事件，是最先落后的阶段。 |
| v0.22.0 之后（`75b4f2e6`） | 同上 | 该构建的默认值（拉取批量 256），放置固定同上，实例使用明文 HTTP（`dcctl bootstrap --no-tls`），[发布到 stream leader](./observability.md#leader-affinity) 先关后开 | 未测量：仅三分钟测试 | 提供 14,000 事件/秒时，摄取接受每秒 13,825 个事件，单个 `device-management` 副本解析 12,729，经逐事件检查每个事件均恰好存储一次；积压 19 秒清空。开启发布到 stream leader（此后的默认值）后，解析每秒 13,512，接受 13,397，积压 8 秒清空。这些是三分钟上限，不是持续速率。运行入站事件 stream leader 服务器的节点 CPU 为 93% 至 95%。 |
| v1.0.0（发布候选版本，同一提交） | Google Kubernetes Engine（`us-east4-b`），3 × t2d-standard-4 服务节点、3 × n2d-standard-4 数据库节点（仅用于数据库）和 1 × n2d-standard-4 负载生成器节点，标准持久化启动盘，`--ha`，事件存储卷在任何流量之前扩容到 64 GiB | 已发布的发布候选版本镜像及其默认值（`dcctl install --ha`，然后 `dcctl bootstrap --no-tls`），放置交给调度器和代理，失败即关闭的 MQTT 确认关闭（默认） | 约 6,000 事件/秒，混合负载 | 一次 60 分钟的混合负载测试：HTTP 2,500 事件/秒，1,500 个 TLS MQTT 会话各每秒 1 个事件，以及经检测规则的 2,000 事件/秒，另有约 200 事件/秒触发命令的流量，同时发送约 11 条命令/秒。共接受约 2,140 万个事件，持续约每秒 5,950 个。HTTP（接受 8,828,044 个）和 MQTT（确认 5,400,000 个）经逐事件检查均恰好存储一次：无缺失、无重复存储、无意外事件；检测探针的 5,400 个告警周期全部触发并清除，每条发出的命令均存储一次。没有 Pod 重启。稳态下，检测延迟中位数约 1.0 秒，规则动作在第 99 百分位 96 毫秒内分发，存储在第 99 百分位耗时 109 至 123 毫秒，MQTT 发布在第 99 百分位 21 毫秒内被确认。这一小时中包含一次对 `event-sources` 的 60 秒刻意停止；以上数字取自该窗口之外，其间被拒绝的 1,708 个 HTTP 请求和超时的 248 个均未存储。最繁忙的服务节点 CPU 为 85% 至 92%（第三个为 67% 至 72%），因此在这一混合负载下，该配置已接近这三个服务节点所能承载的上限。测试租户的接入上限为测试而提高。 |
| v1.1.0 之前的开发构建（`7917eae7`） | Google Kubernetes Engine（`us-east4-b`），3 × t2d-standard-4 服务节点、3 × n2d-standard-4 数据库节点、1 × n2d-standard-4 负载生成器节点，以及由 3 个 t2d-standard-4 私有节点组成的代理节点池（为代理设置了污点），100 GB 标准持久化启动盘，默认存储类为 `premium-rwo`，`--ha` | 该构建的默认值（`dcctl install --ha`，然后 `dcctl bootstrap --no-tls --no-escrow`），放置交给调度器，代理（上游原版，未做修改）移到其节点池上，事件信封关闭，失败即关闭的 MQTT 确认关闭（默认），Go 性能剖析开启，两个数据库均启用 `pg_stat_statements` | 约 6,200 事件/秒，混合负载；仅 MQTT 最高 5,250 事件/秒 | 混合负载：HTTP 2,500 事件/秒，1,500 个 TLS MQTT 会话各每秒 1 个事件，以及经检测规则的 2,000 事件/秒，另有命令流量，预热 4 分钟后取 15 分钟稳态窗口。稳态窗口内入库 6,211 事件/秒。在整个运行期间（含预热），HTTP（接受 2,850,000 个）经逐事件检查均恰好存储一次：无缺失、无意外事件；MQTT（确认 1,710,000 个）的已确认总数与已持久化总数一致，未逐个检查事件。存储耗时中位数 17.6 毫秒、第 99 百分位 107.4 毫秒，MQTT 发布在第 99 百分位 17.9 毫秒内被确认，没有容器重启。MQTT 上限（在重新均衡代理的流领导者之后）：TLS MQTT、QoS 1、每个会话每秒一个事件，每一步使用各自全新的租户，预热 3 分钟，稳态窗口 11 分钟。在 4,500 和 5,250 事件/秒时，已确认总数与已持久化总数一致（未逐个检查事件），确认时间的第 99 百分位分别为 10.6 和 27.6 毫秒；在 6,000 时为 60.1 毫秒，超过 50 毫秒的界限。三个代理节点中最繁忙的一个自 4,500 事件/秒起 CPU 为 86% 至 90%，而服务节点为 17% 至 22%，数据库节点为 14% 至 32%。每个数字均来自一次运行。测试租户的接入上限为测试而提高。 |

v0.18.0 两行在该版本测量，v0.19.0 行在其发布候选版本，两行 10,000 在并入 v0.22.0 的开发构建，下一行在 v0.22.0 之后的开发构建，v1.0.0 行在其发布候选版本（与 v1.0.0 同一提交），v1.1.0 行在发布前的开发构建（`7917eae7`），其余在 v0.18.0 与 v0.19.0 之间的开发构建。负载生成器均在独立节点，事件存储均采用复制式高可用。最后六行中，每个事件携带一个读数，来自一个为测试提高了接入上限的租户（v1.1.0 行的混合负载中，每种负载一个租户）。

v1.0.0 行之前的三行固定了放置，而非交给调度器，以便比较各次测试：一个服务节点运行入站事件 stream 的 leader 代理服务器，以及 `device-management`、`event-processing` 和一个 `event-management` Pod；另一个运行 `event-sources` 和另一个 `event-management` Pod；第三个运行 `device-state` 和已解析事件 stream 的 leader 服务器。测试会重启 Pod，直到每个服务的代理连接在每次测试中都位于同一服务器。在此集群上放置很重要：在一次提供 10,800 事件/秒的三分钟测试中，仅一个消费者的 leader 位于入站事件 leader 的服务器上，就使解析速率降低约 9%。默认安装由调度器和代理决定放置，尚未以这种方式在每秒 10,000 个事件下测量；v0.19.0 行是以这种方式测量的。这些结果仅描述该工作负载和集群，不是容量保证。

v0.18.0 默认瓶颈为 `device-management` 解析器池，其后是 `event-sources`、`device-state` 的 CPU 上限，上述配置已提高它们。提高后存储成为瓶颈：5 个写入器、每批最多 32 个事件，从每秒 4,400 个事件起批次全满，每次提交约 38 毫秒，存储止于约每秒 4,200。因此 `event-management` 现默认 10 个写入器、每批最多 64 个，见[事件持久化](./observability.md#event-persistence)。

v0.18.0 调优行使用：`device-management` 两副本，`resolution.workers: 32`、`rdbConfiguration.maxOpenConnections: 48`；`event-sources` 两副本；`event-management` 的 `persistence.writers: 10`、`persistence.maxBatch: 64`，位于无事件存储主实例的节点；`device-state` 的 `projection.writers: 5`、`projection.maxBatch: 64`、`projection.lingerMillis: 25`；CPU 上限 4 核（`event-processing` 为 2 核），内存上限 1Gi。之后调优行保留单副本 `device-management` 默认值，其他事件存储和状态配置相同，对 `device-management`、`event-sources`、`event-management`、`device-state` 设置 4 核 CPU、1Gi 内存上限。`event-management` 最多约用 1.7 核，未在默认 2 核上限下测量。所有测试平均批次小于 32，不能证明 64 比 32 有帮助。每秒 6,000 个事件时平均每批约 21 个；更高输入下平均 28 至 30，尚未达到上限，但存储速度不再增长，三个节点中两个（包括事件存储节点）CPU 达 86% 至 95%。未单独确定哪个限制速率，但此三节点集群需要更多节点后才值得进一步服务调优。采用新持久化默认值的默认安装已在从被替代行起各行的分离集群上测量，持续每秒 6,000 个事件，放置固定时为每秒 10,000 个事件，自 v0.19.0 行起 `event-management` 为两个 Pod；未在前四行的三节点集群测量。

#### 事件存储卷 {#event-store-volume}

每个事件存储实例有 32Gi 卷，`--ha` 下有三个（`--compact` 下每个 4Gi）。
按[每个已存储事件 756 字节](./tuning-an-instance.md#event-store-sizing)，并在备份跟得上时
为卷上的 WAL 预留约 1.1 GB，32Gi 在扣除工作余量之前可容纳约 4,400 万个事件，
相当于单租户默认上限每秒 1,000 个事件下约 12 小时。

请根据流量、计算指标增加的测量行、保留期和 WAL 余量规划卷容量，见[事件存储容量规划](./tuning-an-instance.md#event-store-sizing)。

事件存储压缩日志中的页映像（`wal_compression = lz4`）。每次检查点后首次修改页面会将整页写入日志，此存储中多数为索引页。在 v0.18.0 之后的开发构建对比中，集群结构与[实测吞吐量](#measured-throughput)相同，但调优不同；提供每秒 5,200 个事件时，压缩使每存储事件日志从约 3.0 KB 降至 1.7 KB，日志容量迫使的检查点比例相近地从每百万事件 5.8 次降至 3.2 次。不改变卷可容纳事件数：备份跟得上时日志仍约 1.1 GB，因此上述容量保持成立。[备份存储容量](#backup-store-size)在此压缩、时间优先键及 zstd 归档之前测量，所以估计偏大：发布基准中事件存储归档 WAL 约每事件 0.47 KB，而容量计算假设两个数据库合计 1.9 KB；关系型占比未重新测量。关系型数据库不压缩其日志。

单实例、[默认备份存储](#backup-store-size)下，持续摄取会先填满此卷，`DatabaseVolumeFillingFast` 提前预警。多个实例、备份存储较小或事件卷扩大时，备份存储可能先满，停止归档后未发送日志堆积在此卷，直到卷也满、数据库停止；[告警](./observability.md#backup-archiving)在两者之前预警。用于长期运行的实例可通过事件管理 `lifecycle` 中的 `retentionDays` 限制存储数据，但不限制归档。

容量在实例创建时固定。`dcctl upgrade` 应用其他事件存储配置，保留当前卷容量。StorageClass 支持扩容时可执行：

```bash
kubectl -n dci-<instance> patch clusters.postgresql.cnpg.io dc-tsdb --type merge \
  -p '{"spec":{"storage":{"size":"64Gi"}}}'
```

扩大此卷会改变备份存储先满的临界点。备份存储需增加约此处增量的五倍，见[备份存储容量](#backup-store-size)。

## 初始化之后 {#after-bootstrap}

命令打印命名空间、**超级用户**凭据和通过集群 Ingress 访问方式。超级用户为 `superuser@devicechain.local`，没有默认密码。初始化为实例生成密码，保存于实例命名空间的 Secret `dci-<instance>-superuser`，只在生成密码的运行结束时显示一次，或完成此前尚未显示密码便失败的初始化时显示。仅当输出为终端时才会打印；管道或重定向的输出（例如 CI 日志）会改为指明该 Secret。再次读取或在脚本中读取：

```bash
kubectl -n dci-my-instance get secret dci-my-instance-superuser -o jsonpath='{.data.password}' | base64 -d
```

### 超级用户密码 {#superuser-password}

用户管理服务只在首次面对空身份表启动、创建超级用户时读取此密码。之后 Secret 仅记录最初密码。在控制台改密码不会更新它。初始化**恢复**实例及身份时，超级用户保留恢复前密码；报告不显示 Secret 值，并提示它可能不是当前超级用户密码。

早期版本初始化的实例没有此 Secret，其超级用户使用当时公开的默认密码创建。`dcctl upgrade` 或对运行实例重跑初始化（恢复或 `--allow-legacy-db-removal`）都不更改密码、不生成 Secret，并在结束时说明。如果尚未改过，请在控制台修改。

仅用 Helm 而非 `dcctl` 安装时，必须在用户管理首次启动前自行创建此 Secret，包含 `password` 键，或用 chart 值 `instance.superuserSecret` 指定其他 Secret。缺少时用户管理拒绝创建超级用户。

### 登录控制台 {#sign-in}

实例包含 **Web 控制台**。Ingress 在主机根路径 `https://<host>/` 提供控制台，将 `https://<host>/api/<area>/graphql` 路由到已启用且提供公开 API 的领域服务。在浏览器打开后，用超级用户邮箱及密码登录。

新实例**没有租户**，会进入管理控制台 `/admin`，创建首个租户并分配成员资格。切换到租户后进入租户控制台。无界面或仅摄取实例可用 chart 的 `frontend.enabled` 禁用控制台。

检查运行实例：

```bash
kubectl --context <kube-context> get pods -n dci-my-instance
```

### 运行模拟 {#run-a-simulation}

可用**模拟**为控制台提供动态设备群。`sim create` 在实例创建具有范围限制的身份和租户，写入 `dc-simulator` 启动读取的握手文件：

```bash
dcctl sim create demo --instance my-instance --server localhost
```

模拟器通过真实硬件相同的设备协议发送遥测及告警，见[使用模拟数据体验](../intro.md#trying-it-with-simulated-data)。

所有与实例平台 API 通信的命令（`sim`、`events failed`、`dead-letters`、`attr`、`presence`、`product`、`tenant-deletion`、`test` 和 `device register`）都接受相同的选择器参数。`--server`（`-s`）指定主机；`--instance`（`-i`）指定实例：在 `sim` 中它是事件接入路径中的实例 id，在其他命令中，未给出 `--server` 时，它会使用该实例声明时的主机（以及 TLS 设置，除非给出了 `--tls`）。例如 `dcctl events failed -i my-instance -t acme ...`。

你可以试试以下三个内置清单，体验不同的仪表板和遥测。使用 `--manifest officepulse` 可模拟两层楼、八个房间以及电表和水表组成的智能办公室，一天压缩为 24 分钟。使用 `--manifest campuspulse` 可模拟八栋楼的校园，一天同样为 24 分钟，提供用电和用水看板，以及在触发告警时自动切换到相应楼宇的大屏。使用 `--manifest drone-race` 可运行由种子确定的八设备竞赛，包含高度数据以及过门和单圈参考时间。使用 `dcctl sim create` 输出的文件运行 `dc-simulator --handshake <file>`。创建模拟需要平台超级用户身份。如果你能访问实例的 Kubernetes Secret，`dcctl` 可以从该 Secret 读取超级用户密码。

### 稍后添加功能领域 {#enable-area}

实例运行其配置档所列的功能领域，以及初始化时通过 `--enable-area` 添加的领域。要为已在运行的实例添加领域（例如在 `default` 实例上添加出站连接器、AI 推理或 MCP），使用 `dcctl enable-area`：

```bash
dcctl enable-area local my-instance outbound-connectors --dry-run
dcctl enable-area local my-instance outbound-connectors
```

- 在接触集群之前，先按功能领域目录检查名称。在写入任何内容之前，检查实例新的领域集合是否缺少依赖：例如 `outbound-connectors` 需要 `event-processing`，而 `telemetry` 配置档不运行它，因此两者都要列出。
- 该领域记录在实例上，因此之后的 `dcctl upgrade` 会保留它。
- 实例的应用方式与 `dcctl upgrade` 相同（消息代理和事件存储、配置文档，然后是服务），使用实例当前运行的版本，命令会等待所有服务就绪。因此与升级一样，它需要在保存实例状态的机器上运行，需要 `tofu` 或 `terraform`。启用 `automation` 时，`dcctl` 会为它补齐缺少的数据库密码和申请服务令牌所需的凭据。
- 它不改变版本。当你的 `dcctl` 与实例属于不同发布版本时会拒绝执行；请先[升级](./releases-and-upgrades.md)实例。
- 列出实例已在运行的领域不会改变任何内容。如果实例上一次运行没有完成，命令会重新应用实例，从而完成中途停止的 `enable-area`。
- 该领域在应用任何内容之前就已记录。如果命令中途停止，该领域仍保持记录：再次运行 `dcctl enable-area`，或下一次 `dcctl upgrade`，都会完成其部署。
- 启用领域只会部署它，不会配置它。有些领域需要先设置才能发挥作用。`update-management` 将制品保存在[对象存储](#object-store)中，对象存储在初始化时选定，之后无法添加；没有对象存储时，服务会运行但拒绝所有制品，命令会对此给出提示。在并非由 `dcctl` 创建的集群上，访问模式为 `ReadWriteOnce` 的 `filesystem` 存储只能供一个 Pod 使用，因此在 `user-management` 之外添加 `update-management` 会在写入任何内容之前被拒绝。（`default` 配置档已包含 `update-management`；在这类实例上，使用这种存储时它会在没有对象存储的情况下运行并拒绝制品，初始化或升级时会给出提示。）`lwm2m-ingest` 使用通过 `--lwm2m-identities` 提供的预共享密钥和证书认证设备；之后再添加时，它会运行但拒绝所有握手。

### 再次移除领域 {#disable-area}

`dcctl disable-area` 从运行中的实例移除一个领域，**并保留其数据**。在此版本中，它适用于绑定了专属数据库登录和专属签发凭据的领域：`automation`。其他任何领域都会被拒绝，因为领域可能保存数据，将其从部署中移除会使这些数据无服务可用。

```bash
dcctl disable-area local my-instance automation --dry-run
dcctl disable-area local my-instance automation
```

- 它等同于 [`dcctl upgrade`](./releases-and-upgrades.md)：从实例已记录的领域中去掉该领域，并使用实例当前运行的版本。当你的 `dcctl` 与实例属于不同发布版本时会拒绝执行，连接集群的选项与升级相同。实例配置档本身部署的领域（例如 `full` 中的所有领域），或被其他已启用领域依赖的领域，会被拒绝并说明原因。
- 该领域的 Deployment 和迁移 Job 随 release 一起移除，user-management 不再挂载该领域的凭据。之后，命令按以下顺序移除 release 从未拥有的内容：为便于查看而保留的、该领域失败的迁移 Job 和 Pod；该领域的数据库登录；以及 dcctl 为其写入的五个 Secret（签发凭据、数据库登录、运行时配置文档、迁移配置文档和意图事件游标密钥）。只有此实例的 `dcctl` 写入的 Secret 才会被删除，其他任何 Secret 都会被拒绝。
- **只有在数据库登录不拥有任何对象时才会将其删除。** 命令会检查它确实是 dcctl 为该领域创建的登录，将其切换为无法再登录，结束该登录自己的会话；如果该登录拥有任何对象，命令会停止、列出这些对象，并且不删除任何内容。请自行移动或删除这些对象，然后再次运行命令。否则，命令会逐一撤销该登录在实例数据库中被授予的每项权限，然后删除该登录；它执行的任何操作都无法删除数据表。
- **该领域的 schema 和数据行不会被触碰。** 再次启用该领域会创建新的登录和新的凭据，原有数据仍然存在。租户清除仍会清除已停用领域的数据行。
- 可以事先发现的拒绝情形（dcctl 未写入的 Secret、拥有对象的登录）会在任何更改之前给出。如果在该领域已离开 release 之后才发现，该领域保持关闭，它保存的内容保持原样，错误信息会说明本次运行已经更改了什么；排除原因后再次运行命令即可。被中断的运行也以同样的方式完成。对已经关闭且没有任何遗留的领域运行该命令，不会改变任何内容：命令会先检查集群确实不再运行该领域，如果仍在运行，则将其从 release 中移除。
- 数据库恢复之后，请运行 `dcctl upgrade`：如果该领域仍处于启用状态，它会重新创建该领域的登录和 Secret。

## 删除实例 {#destroy}

```bash
dcctl destroy local my-instance
```

`dcctl destroy` **只删除指定实例**，依次执行：

1. 删除 Helm release。命名空间属于 release，卸载会删除命名空间及所有内容，包括 NATS 代理和事件存储。
2. 通过 `tofu destroy` 删除基础设施状态仍持有的内容。打印 OpenTofu 删除计划，但省略输出值列表，因为销毁时部分值由默认配置推导，不能正确描述实例设置。
3. 删除共享关系型数据库上的实例数据库及登录。
4. 删除尚存命名空间。Helm 安装前失败的初始化没有 release 可卸载，但可能留下命名空间。销毁等待其完全消失。
5. 如果事件存储备份位于集群自有对象存储（[默认目的地](#default-backup-destination)），删除事件存储归档路径下全部预写日志和基础备份，并检查路径已为空。
6. 确认删除对象确实不存在，才删除 `~/.devicechain/instances/<instance>/` 下本地状态。

根密钥托管文件保留，见[灾难恢复](./disaster-recovery.md#after-destroy)。

### 实例备份的处理 {#destroy-backups}

销毁在做任何更改之前，先读取实例的事件存储归档到哪个路径并将其打印出来；只有在实例的命名空间消失、不再有任何内容写入该路径之后，才会删除它。它只删除这一个路径，别无其他：不删除共享关系数据库的备份，不删除其他实例的备份，也不删除同一实例名称下留下的更早归档。

- **你自己提供的对象存储中的备份**（`dcctl install --backup-credentials-file`）从不删除。它们是比集群存在得更久的那一份副本。销毁会打印它们所在的位置；不再需要时请自行删除。
- **`--keep-backups`** 也会保留集群内的备份。如果你打算在同一集群中用 `dcctl bootstrap --restore-tsdb-from` 从这些备份重建实例，请使用它：不带该标志的销毁恰好会删除恢复所读取的那个归档。`dcctl destroy --all` 也接受 `--keep-backups`，并将其应用于每个实例。
- 实例事件存储的**卷快照基础备份**（`dcctl install --backup-snapshot-class`）位于其命名空间中，无论是否使用 `--keep-backups`，都会随命名空间一起删除。任何恢复都不读取它们：`--restore-tsdb-from` 读取的是备份存储，而 `--keep-backups` 保留的正是它。
- **如果无法访问对象存储**，或者销毁无法判断哪个路径属于该实例，销毁仍会完成。它会说明留下了什么，其最后一行也不会把实例报告为已完全销毁。

在事件存储删除之后被中断的销毁（包括在删除备份期间被中断的）会记住它读取到的路径，因此再次运行仍会删除这些备份。

本版本之前的版本会把已销毁实例的备份留在集群内存储中，而且没有任何组件会删除它们。销毁在删除实例自身的备份之后，会列出桶中看起来像是同一实例名称更早归档的路径，并保留它们。如果它保留了实例自身的备份（使用 `--keep-backups`、使用外部存储，或者无法访问存储或无法从中删除），则不会列出任何内容。要手动查找并删除这类归档，请通过端口转发访问存储，并使用任意 S3 客户端，例如 AWS CLI：

```bash
kubectl -n dc-system port-forward svc/dc-object-store 9000:9000 &
export AWS_ACCESS_KEY_ID="$(kubectl -n dc-system get secret dc-object-store-credentials \
  -o jsonpath='{.data.MINIO_ROOT_USER}' | base64 -d)"
export AWS_SECRET_ACCESS_KEY="$(kubectl -n dc-system get secret dc-object-store-credentials \
  -o jsonpath='{.data.MINIO_ROOT_PASSWORD}' | base64 -d)"
aws s3 ls s3://devicechain-tsdb/ --endpoint-url http://127.0.0.1:9000
aws s3 rm --recursive s3://devicechain-tsdb/<path>/ --endpoint-url http://127.0.0.1:9000
```

每个运行中的实例都归档到其事件存储所指定的路径下；可用 `kubectl -n dci-<instance> get clusters.postgresql.cnpg.io dc-tsdb -o yaml` 查看（`spec.plugins` 下的 `serverName`）。只删除没有任何运行中实例使用、也不会有人从中恢复的路径。

如果某一步失败或被中断（包括等待超时时命名空间仍在终止），销毁会以错误退出并保留本地状态。再次运行同一命令会从中断处继续。

如果实例仍在运行，但其本地基础设施状态缺失（已丢失，或实例是从另一台机器初始化的），销毁会**拒绝**，因为没有这份状态就无法执行基础设施销毁。`--without-state` 仍会通过实例的 Helm release、数据库和登录以及命名空间将其移除，并报告已跳过基础设施销毁。本地状态早于基础设施拆分为集群部分和实例部分的实例，也会在任何更改之前以同样的方式被拒绝，同样需要 `--without-state`。`dcctl destroy --all` 接受 `--without-state`。

销毁不删除集群或 `dcctl install` 的前置组件，下一次初始化无需先安装。删除再以同名初始化是重建实例的方法。但早于 `dcctl install` 的实例还需重建集群，见[版本与升级](./releases-and-upgrades.md#pre-declaration-recreate)。

kind 集群已由 `kind delete cluster` 删除时，只有实例拥有集群记录且记录中的上下文不再响应，销毁才会清理本地状态。猜测绝不会作为集群已不存在的依据。没有记录时会执行正常卸载，无法连接集群则失败；请传入 `--kube-context`，或者确认集群确实已不存在后手动删除实例目录。清理范围，包括实例目录及 `dcctl install` 创建、kind 删除后留下的 `~/.devicechain/clusters/<cluster-uid>/` 集群目录，见[安装集群](#install)。会打印：

```text
removing the gone cluster's local state (~/.devicechain/clusters/<cluster-uid>)
```

目前没有卸载命令。删除 `dcctl install` 创建的本地集群时，按[安装集群](#install)直接使用 kind。保留集群时见[移除集群](#removing-a-cluster)。
