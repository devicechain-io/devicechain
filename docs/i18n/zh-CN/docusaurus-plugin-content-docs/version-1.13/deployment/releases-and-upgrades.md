---
sidebar_position: 4
title: 发布与升级
---

# 发布与升级 {#releases--upgrades}

DeviceChain 以预构建、带版本的容器镜像及 Helm chart 发布。
运行时**不需要**构建任何内容：拉取已发布版本、安装 chart，即可通过滚动更新原地升级。

:::warning 某些版本无法直接升级

- **由 `v0.16.0` 或更早版本构建的实例**无法升级到之后的版本，因为它没有记录实例声明。参见[从较早版本升级](#pre-declaration-recreate)。
- **`v0.19.0`：事件存储包含超过 4,000,000 条尚未压缩的行**，或某张表超过 500 个 chunk、且无法移除最旧事件的实例。首次启动会重建这些行上的事件键，超过边界就拒绝。从 `v0.17.x` 或 `v0.18.x` 升级时，请先阅读[该版本的说明](https://github.com/devicechain-io/devicechain/blob/v0.19.0/docs/docs/deployment/releases-and-upgrades.md#v0190-upgrade)。

如果属于其中任何一种情况，执行其他操作前，先阅读对应章节。
:::

:::caution 请经由 v0.23.0 升级
`v0.23.0` 之后的版本以 `v0.22.0` 及更早版本无法读取的形式写入事件。从 `v0.22.0` 或更早版本升级时，请先将每个实例升级到 `v0.23.0`，再升级到之后的版本。参见[事件在代理上的编码格式](#event-wire-format)。
:::

## 发布线 {#release-lines}

每个次版本开启一条发布线，其补丁版本属于该发布线。最近三条发布线的完整说明在下方按从新到旧排列。较早的发布线在[较早版本](#older-releases)中保留简短条目。

- **[v1.13](#v1130-upgrade)**: [v1.13.0](#v1130-upgrade)
- **[v1.12](#v1120-upgrade)**: [v1.12.0](#v1120-upgrade)
- **[v1.11](#v1110-upgrade)**: [v1.11.0](#v1110-upgrade)

## 版本模型 {#versioning-model}

每次发布对应一个语义版本 Git 标签（`vX.Y.Z`）。
同一版本覆盖**全部组件**：各服务镜像、Operator、Helm chart 和 `dcctl` CLI 都以相同版本发布。
无需考虑逐服务版本不一致：一次部署只有一个统一版本号。

两个命令移动全部组件，分工遵循组件的**生命周期**。
Operator 是每集群一个控制器，由集群上的所有实例共用，因此 `dcctl install` 随集群其他前置组件一起更新它。
配置文档、chart release 和服务镜像属于实例，由 `dcctl upgrade` 逐实例更新。
步骤参见[滚动升级](#rolling-upgrades)。

- **稳定版本**使用 `vX.Y.Z`，例如 `v1.2.0`。`:latest` 标签跟随最新稳定版。
- **预发布版本**使用 `vX.Y.Z-rc.N`，例如 `v1.2.0-rc.1`，不会移动 `:latest`。

## 1.0 之前的稳定性 {#pre-10-stability}

:::warning 本节描述 v1.0.0 之前的发布

`v1.0.0` 是首个稳定版本，[版本与升级策略](./versioning-policy.md)自该版本起适用。在 **v1.0.0** 之前，任何发布，包括补丁发布，都可能改变 API、Schema 或行为，不提供兼容层。
这是有意的：数据模型仍在稳定过程中，我们更倾向于干净切换，而非永久维护兼容层。

**每项破坏性变更都会列在对应发布说明最前面。升级前务必阅读。**
它们是权威清单；仅凭版本号无法判断该发布对你的部署是否安全。

:::

具体而言，v1.0.0 之前的发布可能：

- **收紧验证**，让以前成功的请求被拒绝，通常因为它过去被无声接受或丢弃；
- **改变或删除 GraphQL 字段**，不经过一轮弃用；
- **修改数据库 Schema**，降级也无法撤销；
- **直接替换迁移基线**，完全移除升级路径，而非仅让它单向。
  发生时发布说明会在开头明确指出，唯一前进方式是重建实例。`v0.9.0` 和 `v0.10.0` 就属于这种发布；
- **不再能从较旧实例升级**，原因甚至与 Schema 无关。
  `v0.16.0` 后的版本读取旧版从未记录的实例声明，缺失时拒绝，而不是猜测；
- **超过数据规模边界时拒绝原地升级**：`v0.19.0` 拒绝超过 4,000,000 条尚未压缩行的事件存储，
  或超过 500 个 chunk 的表，并在说明开头指出。

上面的“通过滚动更新原地升级”描述滚动升级的*机制*，不是承诺 1.0 之前变更版本后，现有 API 调用仍具有相同含义。

从 v1.0.0 起，本节替换为语义版本兼容承诺：只有主版本可以包含破坏性变更。参见[版本与升级策略](./versioning-policy.md)。

GA 之前发布频繁，因此**次版本**表示里程碑，例如重要功能或子系统落地；
**补丁版本**承载持续修复和加固。此阶段补丁升级不自动等于低风险，仍以发布说明为准。

## 镜像 {#images}

镜像发布到公开 GitHub Container Registry 的 `ghcr.io/devicechain-io` 下，
例如 `ghcr.io/devicechain-io/device-management`。
它们支持多架构（`linux/amd64` 和 `linux/arm64`），基于 distroless nonroot 镜像构建，
以非特权用户运行，无 shell，攻击面最小化。

注册表公开，因此拉取已发布镜像无需凭据。

## 安装指定版本 {#installing-a-specific-version}

将镜像标签固定为所需发布：

下面的 `DC_ROOT_KEY` 是实例密钥存储的根密钥，每种 profile 都必需。
用 `openssl rand -base64 32` 生成一次，在每次安装和升级中原样传入。
原因参见[使用 Helm 部署](./kubernetes-operator.md#deploying-with-helm)。

将 `<version>` 替换为真实发布标签，[发布页面](https://github.com/devicechain-io/devicechain/releases)提供清单。
未发布值会在拉取时失败，而非安装时失败。

```bash
helm install dc deploy/helm/devicechain \
  --set instance.id=devicechain \
  --set instance.config.infrastructure.secrets.rootKey="$DC_ROOT_KEY" \
  --set image.tag=<version>
```

Helm chart 本身也以 OCI 制品发布，因此无需检出仓库即可安装。
chart 版本是去掉前导 `v` 的发布版本：`--version 0.16.0` 安装 `v0.16.0`。
无需查找另一套版本号；`helm show chart oci://ghcr.io/devicechain-io/charts/devicechain` 显示最新版本，
`--version` 会拒绝从未发布的版本：

```bash
helm install dc oci://ghcr.io/devicechain-io/charts/devicechain \
  --version <chart-version> \
  --set instance.id=devicechain \
  --set instance.config.infrastructure.secrets.rootKey="$DC_ROOT_KEY" \
  --set image.tag=<version>
```

chart 也列在 [Artifact Hub](https://artifacthub.io/packages/helm/devicechain/devicechain)，
展示每个发布版本、默认值和渲染后的模板。

### 升级仅用 chart 安装的实例 {#chart-only-upgrade}

通过 `helm install` 而非 `dcctl bootstrap` 安装的实例，使用 `helm upgrade` 升级，
且仍有一个 `dcctl` 路径没有的陷阱。

`dcctl upgrade` 不适用：它从集群读回实例声明和配置文档，而仅用 chart 的安装没有这两者。

下方 release 名为 `dc`，因为上面的 `helm install` 选择此名。
通过 `dcctl bootstrap` 安装的实例，其 release 按实例命名：`devicechain` 安装为 `dc-devicechain`。
针对这些实例执行任何 `helm` 命令时，应使用该名称。

```bash
helm get values dc -n default -o yaml > dc-values.yaml

helm upgrade dc deploy/helm/devicechain \
  -n default \
  -f dc-values.yaml \
  --set image.tag=<new-version>

rm dc-values.yaml   # this file holds your instance's secrets
```

:::warning 保留原值：只使用 `--set image.tag=…` 不会成功
陷阱在 Helm 的规则。完全**不传**值的升级会复用 release 已有值。
但只要传入*任何*值，包括升级必需的单个镜像版本 `--set`，Helm 就从 chart 默认值开始，
安装时设置的所有内容都消失。包括实例根密钥，没有它无法读取运行中实例的已存储密钥。

发生时不会损坏数据，因为 chart 缺少根密钥时拒绝渲染：

```
Error: UPGRADE FAILED: execution error at (devicechain/templates/instance-config.yaml:21:4): instance.config.infrastructure.secrets.rootKey is required: every instance seals its token-signing key under it, along with any integration credentials it stores, and user-management cannot start without it. Set it to a base64 256-bit key (openssl rand -base64 32); dcctl bootstrap mints one automatically.
```

`--reuse-values` 也可用，但 chart 默认值跨版本改变时，它会无声保留旧条目。
因此更建议导出值，并通过 `-f` 传入，让你能够看到它们。
:::

:::caution 实例配置来自你管理的 Secret 时
通过 `instance.existingSecret` 挂载非 chart 写入的 Secret，即 External Secrets 和 sealed-secrets 常用形态，
现在必须满足四项条件。任何一项不满足，`helm upgrade` **在渲染时失败**，不会继续。
release 中不会发生任何变化；拒绝就是全部效果。

- **Secret 必须命名为 `dci-<instance.id>-config`**，位于实例命名空间。
  其他名称会被拒绝，因为 `dcctl` 按这个固定名称读回配置，判断实例是否存在；
  缺少 Secret 会被视为新安装，重跑会在运行中的实例上生成新的根密钥、数据库和代理凭据。
  如果 Secret 使用其他名称，升级前以此名称重新创建，例如 External Secrets 的 `target.name` 或 sealed secret 的 `metadata.name`。
- **必须提供 `instance.existingSecretChecksum`**：Secret `instance-runtime` 键下文档的 SHA256，64 个小写十六进制字符。
  chart 无法读取你的 Secret，因此它用来在配置变化时滚动 Pod；没有它，凭据轮换会应用成功却不重启任何组件。
  文档每次改变都应重新计算：

  ```bash
  kubectl get secret dci-<instance.id>-config -n dci-<instance.id> \
    -o jsonpath='{.data.instance-runtime}' | base64 -d | sha256sum | cut -d' ' -f1
  ```

- **`networkPolicy.enabled` 开启时必须提供 `networkPolicy.externalConfigPorts`**，
  用 `nats` 和 `rdb` 键重述文档中的代理和数据库端口。
  否则 chart 从自己的默认值读取，端口不一致会无声阻断服务自身出站流量，表现为代理或数据库中断。
- **`metrics.natsPodMonitor` 开启时必须提供 `metrics.natsBrokerHost`**，即文档中的代理主机名。
  代理位于实例命名空间时使用短 Service 名，位于其他位置时使用 `<service>.<namespace>`。
  它决定 PodMonitor 监视哪个命名空间；不一致的默认值会导致什么也不监视。
  也可设置 `metrics.natsPodMonitor=false`。

每个 `helm` 错误都会指出所需值和原因。
chart 正常写文档时的两项转换，即 `infrastructure.shutdown` 块，以及未部署 AI 功能区时移除
`infrastructure.aiInference`，仍像以前一样由你自行复现。
:::

<a id="zero-downtime-upgrades"></a>

## 滚动升级 {#rolling-upgrades}

升级是**两个命令**：先升级集群，再升级其上每个实例。
chart 和服务设计为逐个 Pod 滚动前进，因此多副本的功能区在滚动期间持续提供服务。下文记录五种例外：
持久接入切换仍是普通升级，但有可见副作用；**`v0.9.0`、`v0.10.0` 和任何由
`v0.16.0` 或更早版本构建的实例完全无法直接升级**；
以及 **`v0.19.0` 中事件存储超过 4,000,000 条尚未压缩行**，
或某张表超过 500 个 chunk 且无法移除最旧事件的情况，参见[检查行数](https://github.com/devicechain-io/devicechain/blob/v0.19.0/docs/docs/deployment/releases-and-upgrades.md#v0190-row-count)。
运行前检查目标版本的发布说明：

```bash
dcctl install local --version <new-version>
dcctl upgrade local devicechain --version <new-version>
```

两条命令都请使用目标版本自带的 `dcctl`：一个 `dcctl` 只会安装并升级到它自己的版本，如果集群是由更旧的 `dcctl` 安装的，`dcctl upgrade` 会拒绝执行。运行 `dcctl install` 时，请使用安装该集群时的同样设置，例如 `--ha` 或 `--compact`。集群上有实例运行时，它会拒绝改变这些设置；参见[重新运行安装](./bootstrap.md#re-running-install)。

:::note 已测量的内容
升级曾在本地集群上手动演练：一个以 `--ha` 安装的实例在 MQTT 流量持续运行时被原地升级（四台设备以 QoS 1 发布，合计每秒 20 条消息，`infrastructure.nats.mqttFailClosed` 保持默认的关闭状态），其代理滚动两次，设备在每次滚动后重新连接。在一次演练中，代理已确认的每条消息之后仍被保存（11,009 条中的 11,009 条）。在另一次演练中，11,262 条已确认消息中丢失了 11 条，全部发生在某台代理服务器重启、MQTT 捕获流更换主节点期间。`mqttFailClosed` 关闭时，无论流量大小，每次代理滚动都应预期出现一个类似的短暂丢失窗口；见 [MQTT：平台代理](../reference/transport-matrix.md#mqtt--the-platform-broker)。这些演练是手动进行的。作为发布关卡的自动升级检查在没有流量的情况下运行。

尚未在生产规模的集群上、持续生产负载下测量过升级，因此 DeviceChain 不承诺不中断的升级。请预期在替换 Pod 的位置出现短暂中断：只有一个副本的功能区，以及每台代理服务器。未使用 `--ha` 时，唯一的代理服务器会重启，期间代理不可用。在断开连接期间发送数据的设备必须重试。
:::

一次发布中的服务镜像、chart、Operator 和 `dcctl` 使用同一版本。
两个命令按组件归属分工：

**`dcctl install` 更新集群。**Operator 的命名空间、CRD、RBAC 和控制器，
从 `dcctl` 内嵌的清单应用。它不属于 Helm chart，chart 内的内容无法更新它。
会应用整个渲染后的清单流，而非只改控制器镜像，因为里面包含 CRD：
若 Schema 停留在实例初次 bootstrap 的版本，会无声丢弃后续发布新增的字段。
此命令也更新集群其他共享前置组件，参见[安装集群](./bootstrap.md#install)。

**`dcctl upgrade` 更新一个实例**，不修改任何共享内容：

1. **实例基础设施**：消息代理 NATS 和事件存储，按本发布提供的 OpenTofu 配置应用，
   确保改变这些内容的发布也到达已有实例，而非只影响新实例。
   参见[升级会应用哪些基础设施](#upgrade-infrastructure)；
2. **配置文档**：各服务从中读取凭据和端点，由本版本 chart 重新组合，并由拥有它的 `dcctl` 写入；
3. **Helm release**：运行服务，滚动到新镜像，并等待每个功能区完成。

**顺序很重要，升级会检查。**实例声明由 Operator 定义，
因此更新实例前，Operator 必须先到新版本。
`dcctl upgrade` 读取集群的 Operator，**拒绝**没有 Operator，或 Operator 明确属于其他发布的实例，
并指出需要先运行的 install 命令。它不会自行应用 Operator：
多实例集群中，升级一个实例时这样做会悄悄连带更新其他实例的控制器。

操作员检查有一种情况只警告，不拒绝。`dcctl install` 会给它应用的定义打上标识；
**手动**安装的 Operator 没有该标识，`dcctl` 无法区分有意手装与被旧 `dcctl` 覆盖。
该检查不推翻无法观察的选择，而是打印所需 install 命令后继续。
如果你并非手动安装 Operator，应把提示视为原本会发生的拒绝，继续前先运行 `dcctl install`。
下面的安装检查是另一项，仍然适用：`dcctl install` 从未完成的集群没有安装记录，
其升级会被拒绝，直到运行过 `dcctl install`。

**升级还会检查 install 已经运行，并且只升级到自身 dcctl 的发布。** Operator 的定义可以在多个发布之间保持不变而控制器已经变化，所以仅检查 Operator 无法发现 `dcctl install` 被跳过。因此 `dcctl upgrade` 还会读取集群中的安装记录（其中记有最后一次完成 `dcctl install` 的 `dcctl` 版本），并在以下情况**拒绝**：该版本早于执行升级的 `dcctl`、某次安装已开始但未完成，或集群没有可用的记录。拒绝信息会指出需要先运行的 install 命令，且不会更改任何内容。在已安装的版本上再次运行升级不会被拒绝，由更新版本的 `dcctl` 安装的集群也不会。从源码构建的 `dcctl` 不参与比较。从本发布起，用更新的补丁版本 `dcctl` 执行普通的 `dcctl upgrade` 也需要先运行 `dcctl install`。

显式的 `--version` 在 `dcctl upgrade` 和 `dcctl install` 中都受同一规则约束，两个方向都是如此。**早于**当前 `dcctl` 的发布会被拒绝，因为它的 chart 和基础设施配置属于它自己的发布，会围绕从未见过这些配置的镜像来规划；要回退，在该发布的说明允许时，请使用旧发布的 `dcctl`。**晚于**当前 `dcctl` 的发布同样会被拒绝，用当前 `dcctl` 去安装也无济于事：安装记录记录的是执行安装的 `dcctl`，而不是传入的 `--version`。请获取新发布的 `dcctl`，用它运行 `dcctl install`，然后再升级。`--version` 等于当前 `dcctl` 的发布和来自你自己的镜像仓库（`--registry`）的标签不受影响。不带 `--version` 的升级只有在实例声明的发布晚于当前 `dcctl` 时才会被拒绝。这两项拒绝都没有跳过选项。

需要查看会改什么时，可以先给任一命令加 `--dry-run`。
`dcctl upgrade` 从实例记录取得目标集群，不作猜测，并明确输出该集群。

:::warning 先升级平台，再升级边缘代理
使用[网关上行](./edge-services.md#gateway-identity)的边缘代理在网关命名空间中发布。如果平台的 `event-sources` 不认识该命名空间，并且开启了 `infrastructure.nats.mqttFailClosed`，它会在消息代理处确认这些消息然后丢弃，而代理这一侧看不出任何迹象。请先完成集群和每个实例的升级（`event-sources` 与 `device-management` 的每个副本，以及消息代理的授权），再重启任何使用该上行的版本的代理。消息代理尚未升级的代理无法订阅其通知，也不会报告其上行已连接。
:::

:::tip 读取所有凭据，不生成任何凭据
`dcctl upgrade` 保留实例当前使用的数据库所有者密码、代理 authority 和登录凭据、跨服务密钥、密钥存储根密钥，
以及在集群部署它们时，监控仪表盘管理员密码和集群内备份存储凭据。
版本变化不能变成凭据变化。

这经过验证，而非只是声明：对运行中实例升级前后，比较所有这些凭据的摘要，
唯一变化是每个服务、控制台和 Operator 的镜像标签。
:::

:::warning 升级不能用于轮换凭据
因为设计上保留凭据，它不会轮换任何凭据。
需要改变凭据时，升级不会替你完成；其中几种目前还没有受支持的轮换流程。
:::

:::note 更新版本，不改变实例形态
profile、拓扑和启用的功能区来自实例自身声明，即 `dcctl bootstrap` 在集群记录的内容，而非这里输入的标志。
改变实例*是什么*是另一个问题，答案也不同：例如提高副本数不会重新复制按旧副本数创建的消息流。要为运行中的实例添加功能领域，使用 [`dcctl enable-area`](./bootstrap.md#enable-area)，它会将该领域记录在声明中。

此命令也有意不做一件事：除让服务执行自身迁移外，不接触数据库数据，而且绝不调整卷大小。
:::

### 运维人员的调优会被保留 {#upgrade-tuning}

升级不会改变实例的形态，但会保留你为它设置的调优。传给 `dcctl bootstrap --values` 或 `dcctl upgrade --values` 的 values 文件会记录在实例上，之后每次升级都会再次应用；`--reset-values` 可将其移除。参见[调优实例](./tuning-an-instance.md)。

MQTT 故障关闭确认也以同样方式保留：`dcctl bootstrap` 或 `dcctl upgrade` 上的 `--mqtt-fail-closed` 会记录在实例上，省略该参数的升级会保留已记录的值，无论开启还是关闭。参见 [fail-closed MQTT](./observability.md#mqtt-fail-closed)。

### 已配置的凭据会被保留 {#upgrade-provisioned-credentials}

你通过文件交给 `dcctl` 的凭据，即 [LwM2M 预共享密钥](./edge-services.md#lwm2m-identities)和 [Sparkplug 代理密码](./edge-services.md#sparkplug-sources)，保存在 `dcctl` 自己写入、位于 Helm 发布之外的 Secret 中。升级不会触碰它们，也不会从发布中读取任何机密内容。早期版本配置了 LwM2M 密钥的实例，其第一次升级会在发布变更之前把密钥迁移到专属 Secret；Helm 历史记录中更早的版本仍保存着旧的值，因此如果这对你有影响，请在升级后轮换密钥。你手动设置在发布的 `lwm2m-ingest` 块上的配置不再随升级保留（只保留身份及其投射）；请把它们放进通过 `--values` 传入的[值文件](./tuning-an-instance.md)。 移除密钥（撤销时则是整个 Secret）要等到发布成功之后，因此失败的升级不会让仍在运行的 Pod 在容器重启时缺少它所读取的密钥；如果发布成功而只有这一步清理失败，`dcctl` 会给出警告并附上完成它的命令。

### 升级会应用哪些基础设施 {#upgrade-infrastructure}

更新服务前，`dcctl upgrade` 应用实例 OpenTofu 配置，即 `dcctl bootstrap` 构建实例时使用的配置。
其中包含实例 NATS 服务器和事件存储：数据库镜像、设置、放置位置，以及备份和归档配置。
升级先计划并打印变化；`--dry-run` 打印计划后停止。
与 bootstrap 一样，需要 `PATH` 中有 `tofu`。
准备配置时会向 provider 注册表或你的镜像索取 provider；dry run 也会在用于计划的本地工作目录中这样做。

它保留实例当前运行配置：如上保留每项凭据，JetStream 卷和事件存储卷保持原大小。
新版本为新实例使用不同大小时，升级会说明；自行扩容参见[事件存储卷](./bootstrap.md#event-store-volume)。
事件存储保留归档路径；恢复过的存储也保留其恢复来源归档。

以下情况会拒绝，且不修改任何内容：

- **本机没有实例状态。**配置状态位于初次 bootstrap 机器的 `~/.devicechain/instances/<instance>/`。
  在该机器升级，或先复制此目录。里面含凭据，应保持私有，权限为 `0700`。
- **计划会删除或替换配置管理的内容**，例如代理或事件存储。
  拒绝会指出对象。对应发布说明会解释如何迁移。
  检查针对配置管理的资源；删除资源内部对象会表现为该资源的变更。
- **计划会缩短事件存储恢复窗口，或不再声明某个分析读取用户**，而升级读取的内容没有声明这些设置。
  这些值是手动设置的，直接应用会清理备份，或让读取用户密码失去管理。
  按下文声明后重新升级。
- **计划会关闭事件存储备份。**任何声明都无法绕过：`dcctl` 根据集群安装方式决定备份是否开启。
  `--skip-infrastructure` 只更新服务，保留事件存储原样。
- **开始前代理或事件存储不健康**，例如服务器未就绪，或存储正在故障转移。先恢复它。
  唯一例外是代理上次滚动未完成，部分服务器已用新设置，而其中一个未就绪。
  只有 apply 能改变正在滚动的目标设置，因此升级会覆盖应用，在计划中说明，并等待新设置完成滚动。
  若所有服务器已运行相同设置但少了一个，例如丢失节点，仍拒绝。
- **计划同时改变事件存储镜像和设置**，且存储不止一个实例；数据库 Operator 拒绝这种操作。
  拒绝会说明应按什么顺序应用。

`--skip-infrastructure` 仅更新服务，与本发布之前的升级行为相同；升级结束时会说明保留了什么。

**你自行设置的配置值。**与 bootstrap 一样，升级使用 `dcctl` 的值应用配置。
声明在实例状态旁 `~/.devicechain/instances/<instance>/infra/instance/` 中的
`terraform.tfvars` 或 `*.auto.tfvars`，或 `TF_VAR_<name>` 环境变量中的值会保留：
每次 `dcctl` apply 时 OpenTofu 都读取它们。手动通过 `-var` 传入的值不会保留。
运维人员通过此方式设置的值包括 `backup_retention_tsdb`、`timescale_analytics_readers`
（参见 [SQL 和 BI 访问](../guides/sql-and-bi-access.md)），以及代理的
`nats_cpu_request`、`nats_memory_request`、`nats_memory_limit`。
升级若降低代理请求或限制，会在计划中打印警告。

这只适用于 `dcctl` 自身不传入的变量，因为命令行 `-var` 会覆盖这些文件和 `TF_VAR_`。
每次 apply，`dcctl` 都会传入：

- **使用 `--compact` 安装的实例**：代理的 `nats_cpu_request`、`nats_memory_request` 和卷大小。
  在 `terraform.tfvars` 设置这些请求对 compact 实例无效。`nats_memory_limit` 不在此列。
- **根据集群安装方式**：数据库备份是否开启（`enable_database_backups`）、快照类
  （`backup_snapshot_class`）和数据库节点放置。通过 `dcctl install` 修改，而非此文件。

升级警告和拒绝会说明某值属于哪种情况。

运行中实例会看到：

- **NATS 服务器设置变化时重启。**`--ha` 下逐个重启，每个 Ready 后下一个才停止。
  没有 `--ha` 时单服务器重启，期间代理不可用，通常约一分钟。
  服务和设备自行重连，期间发布被拒绝。
  节点无法容纳服务器新请求时，会停在 `Pending`：`--ha` 下其他两个仍服务，
  非 HA 下代理一直**停机**，直到有空间；升级最多 15 分钟后失败并说明原因。
- **设备认证回调改为加密，其密钥也随之移动。**过去设备密码会以明文经过代理，任何监听的服务都能读到。
  `dcctl upgrade` 会创建名为 `dci-<实例>-callout` 的 Secret，保存回调的签名种子和新的加密种子，
  只挂载到 `device-management`；实例配置只保留它们的公钥部分。首次执行此变更的升级分两步应用代理，
  以便设备持续连接：先把服务滚动到既能读取加密请求、也能读取未加密请求的响应方，然后才重新应用代理并开启加密。
  第二步是 NATS 服务器的又一次滚动重启。连接在被重启服务器上的设备会自行重连，`--ha` 下在数秒内完成；
  没有 `--ha` 时代理照常不可用约一分钟。若第二步失败，设备仍可连接，再次运行 `dcctl upgrade` 即可完成。
- **所有人需要重新登录一次，登录状态迁入独立账户。**刷新令牌、OAuth 授权码、单点登录记录和登录限流计数，
  过去都放在所有服务共用的 NATS 账户里，任何服务凭据都能读取它们，或把它们复制到自己的流中。
  `dcctl upgrade` 会创建一个新的登录凭据，以及名为 `dci-<实例>-identity` 的 Secret，保存其密码，
  只挂载到 `user-management`。代理新增一个独立的 `IDENTITY` 账户，只有该凭据能进入，
  与另一个账户不共享任何内容。旧的存储桶会被**删除，而不是复制**：其中的令牌曾可被所有服务读取，
  迁移只会让这种暴露继续存在。升级前的所有会话都会结束，人们需要在控制台和仪表板重新登录，
  MCP 和 OAuth 客户端需要重新授权。已签发的访问令牌在到期前仍然有效，默认 15 分钟。
  在 `user-management` 滚动更新期间，到达仍运行旧版本 Pod 的登录或令牌刷新可能在几秒内报错，重试即可成功。
  不会有任何静默丢失：`user-management` 首次启动时会记录它删除的存储桶，`dcctl upgrade` 结束时也会说明。
  代理为添加该账户重启一次，`--ha` 下逐个服务器重启。如果实例声明该账户存在而密码缺失，
  `user-management` 会拒绝启动，而不是退回共用账户。
- **每个功能区获得自己的消息代理登录凭据。**此前所有服务都用同一个共用登录凭据连接消息代理，因此任何 Pod 都可以出示、任何一次配置泄露都会暴露所有服务的凭据。
  `dcctl upgrade` 会为每个使用消息代理的功能区各创建一个登录凭据，并为代理管理再创建一个，各自保存在名为 `dci-<实例>-nats-<功能区>` 的 Secret 中，只挂载到该功能区的 Pod。
  `mcp` 和 `ai-inference` 从不打开代理连接，因此不挂载任何一个。每个登录凭据只被限定在其功能区所使用的范围内：它写入的流、读取时使用的消费者（名称精确指定，因此一个功能区无法改写、领取或确认另一个功能区的消息）、它打开的键值存储桶，以及它自己的答复主题。登录凭据不再能向其他功能区的流发布消息、写入其他功能区的缓存，或订阅其他功能区的答复。这些授权由服务所受检查的同一份声明生成，因此不会落后于服务的实际行为。共用凭据在本次升级中保留在新凭据旁边，权限与以往相同，因此尚未重启的服务仍能连接；在下一次升级之前，它仍在每个 Pod 读取的配置中，因此 Pod 仍可出示它，这还不是针对被攻破服务的边界。再运行一次 `dcctl upgrade` 即可停用它：当每个功能区都已使用自己的登录凭据、且上一次升级已经完成时，该次升级会把共用凭据从代理和实例配置中移除，代理再重启一次，结束时的摘要会说明执行了哪个阶段（或为什么没有停用）。新实例从不拥有共用凭据。停用之后不支持回滚到更早的版本：请重新运行较新版本的 `dcctl upgrade`。另有两项授权有意更宽：event-sources 保留对代理 MQTT 存储的更新权限，user-management 可以在所有流中清除已删除租户的数据，但 event-sources 用来保证已确认消息持久性的那些消费者除外。不使用 dcctl 运行 Chart 并自带消息代理的安装，可以用 `dcctl broker permissions` 打印同样的授权。
  代理为添加这些用户重启一次，`--ha` 下逐个服务器重启。如果实例声明这些凭据存在而某个功能区缺少自己的那一个，该功能区会拒绝启动，而不是退回共用凭据。
  已有的凭据永不替换：升级只创建缺失的。
- **流和存储桶现在由一个管理登录凭据在服务滚动之前创建。**流的配置决定了消息以哪个主题存储，因此让每个服务自行创建和修改它所使用的流，意味着其中任何一个都可以改造某个流来捕获或伪造消息。Chart 现在会在每次安装和升级之前运行一个作业 `<实例>-broker-admin`（Helm 的 pre-install 和 pre-upgrade 钩子）。它使用任何 Deployment 都不挂载的代理管理登录凭据，做的是过去每个服务在启动时各自做的事：创建缺失的对象，把已有对象的主题、去重窗口、丢弃策略、大小上限和副本数恢复为声明的值；对于旧版本以不同保留策略创建的那一个捕获流，则等待它的读取方把积压读完，再按声明重新创建。这一等待可能需要几分钟。服务不再创建或修改任何东西：它检查自己打开的每个流和存储桶是否与其版本的声明一致，缺失或不一致时拒绝启动，并指明是哪个流、哪里不同。如果作业失败，升级会在任何服务滚动之前失败，`dcctl upgrade` 会打印作业的日志；上一版本的服务继续运行。`dcctl broker reconcile <实例>` 会再次运行同一个作业，这也是恢复被手工删除的流或存储桶的办法。功能区登录凭据不再有创建、更新或删除流和存储桶的权利，但有两个有意保留的例外：event-sources 保留对代理自带 MQTT 存储的权限，user-management 保留删除旧的登录状态存储桶副本的权利。event-processing 对 resolved-events 流的重放（重启后的追赶、实时缺口填补和规则预览）现在按序列号读取该流，不会在代理上创建任何消费者，因此没有任何功能区对消息流上其他功能区的消费者拥有权利；管理作业会为此打开该流的直接读取。随之有两处行为变化。缓存存储桶的存活时间固定为五分钟，因为现在由作业创建它们，不再向每个服务询问；device-management 的缓存存活时间设置只限制副本在自己内存中保留条目的时间。在实例配置中调高的副本数会在作业运行时（即下一次升级）生效，而不是在每次 Pod 重启时。上一版本的 Pod 如果在代理更新之后、作业运行之前重启，在尝试重新配置某个流时会被拒绝；向前升级后即可启动。不使用 dcctl 运行 Chart 的安装需要在第一次安装前准备好命名空间和管理登录凭据的 Secret，因为作业在 Chart 创建任何对象之前运行；它可以用 `brokerAdmin.enabled=false` 关闭该作业，并用 `dc-broker-admin` 镜像自行创建流和存储桶。
- **事件存储 Pod 变化时重启**，例如新镜像或放置位置。仅设置变化无需重启，直接重新加载。
  `--ha` 下先重启备用实例，再把主角色切换过去。
  没有 `--ha` 时唯一实例重启，回来前 event-management 无法存储事件。
  事件在接入流中等待并重试，只有失败重试约四分钟后才放弃。
- **两者可能同时重启。**它们一起应用，升级等待两者健康后才更新服务。

改变事件存储镜像的发布，现在通过这一步到达已有实例：它们会重启到新镜像。
对应发布说明会列出其他要求。

#### 代理的领导权会被重新均衡 {#upgrade-broker-leadership}

滚动重启代理服务器后，最后重启的那台不领导任何流或消费者，其余服务器领导全部；在实测负载下，这使发布确认延迟增加了约一倍。服务滚动完成后，触及过代理的升级会请求每个负载过高的流和消费者的领导者把领导权交给一个已同步的副本，并打印每台服务器在前后各领导多少。移动逐个进行，每次都等新的领导者同步后再进行下一个。已经向设备确认过的设备数据所在的流被刻意排除在重新均衡之外：代理自带的 MQTT 流、设备采集流，以及摄入服务写入的所有流。这些流上的领导者变更曾丢失已告知设备“安全”的消息，任何延迟收益都不值得，也没有包含它们的选项；它们的不均衡会在下一次代理滚动时或自行消除。该步骤有时间上限且尽力而为：无法完成时只给出警告，升级仍然成功。`dcctl broker rebalance <instance>` 可按需运行同一步骤，用于以其他方式重启过的代理。在重新均衡之前，承载每个已解析事件的流会保持在不领导设备采集流或入站流的服务器之外（仅当它们的领导者落在同一台服务器时才会移动，仅靠重新均衡可能让它们留在一起）。摘要的末尾会写出这些流由谁领导：已解析事件的流显示为 “separated”；当没有任何已同步的副本位于空闲服务器时显示 “SHARED”（服务器数量少于这类流、空闲服务器上没有它的副本，例如五台服务器配三个副本，或副本落后）；移动失败或被跳过时显示 “NOT CONFIRMED”。设备采集流和入站流从不移动，因此当同一台服务器同时领导二者时，该行只是如实说明，并会在下一次代理滚动时消除。

### 升级还检查什么 {#upgrade-checks}

升级同时检查两件事，因为版本升级可靠地发生在运行实例上，而日历并不保证执行检查。

**代理证书。**消息代理使用有效期一年的证书，由 `dcctl` 在 bootstrap 时创建并保存在集群的 CA 签发。
升级在最后 30 天内，或证书不再覆盖代理互连所用全部名称时重新签发。
后者会发生在实例扩容时，即使证书离过期还很远。
签发使用**同一** CA，无需重新建立信任。仅证书变化时**不会**重启代理：代理原地切换证书，升级随后最多等待五分钟，直到每个代理都报告新证书的到期时间。
若某个代理在此期间未切换，升级会给出警告并重启代理，确保没有代理继续提供旧证书。
若变化不止证书（CA 或服务器数量变化），则立即重启代理；若升级同时更改了代理镜像或配置，则该变更本身就会滚动代理。
条件不满足时，检查运行但不修改。

该证书由 `dcctl` 创建并续期，而不是 cert-manager；cert-manager 只签发实例的网页证书，与代理证书无关。
代理证书位于实例命名空间的 `dc-nats-tls` Secret 中，由 `dcctl upgrade` 重写。
代理在同一 CA 下获得新证书后，会向新连接提供它，而无需重新加载配置，因此证书变更本身不会断开代理已有的 MQTT 会话。
升级确实进行的重启是普通的滚动重启，一次一个代理，与任何代理滚动一样会让设备重新连接。

在 `dcctl` 开始保存 CA 之前 bootstrap 的实例无法原地重新签发。
升级会说明并继续，不会失败；重建实例才能生成新 CA 和证书。

**根密钥托管。**每次升级都检查实例托管制品是否仍保护实际运行的根密钥。
检查**无需口令**：制品记录被保护密钥的指纹，与运行密钥比较不会解开任何内容。

| 检查结果 | 行为 |
|---|---|
| 制品保护运行中的密钥 | 说明后保持原样 |
| 制品保护**不同**密钥 | 明确警告。它通常属于同名旧实例；从它恢复会得到无法读取自身密钥的集群 |
| 没有制品 | 传入 `--escrow-passphrase-file` 或设置 `DCCTL_ESCROW_PASSPHRASE` 时创建一个，否则警告根密钥唯一副本位于集群内 |

这让最初用 `--no-escrow` 创建的实例以后取得托管。
这些结果都不会让升级失败：托管问题涉及未来灾难，而当前升级涉及运行实例；
无法升级的运维人员往往会绕过检查，而非修复问题。

:::note 实例部分过去是 `helm upgrade`
过去流程是用 `helm get values` 把当前 release 的值写到文件，
通过 `-f` 与新镜像标签一起传回，因包含密钥而删除文件，然后单独更新 Operator。

这套步骤仅因实例生成凭据保存在 Helm release 中；一旦传入任意值，Helm 就从 chart 默认值开始，
不手动带上凭据的升级会失去它们。
现在 `dcctl` 拥有配置文档，release 不再保存这些凭据，把密钥写入文件的步骤因此消失。

旧形式留下的缺口是升级停在 `helm` 部分，新服务长期运行在实例最初 bootstrap 的控制器上，且没有错误提示。
上面的拒绝补上此缺口。两个命令仍是两个，因为 Operator 属于集群，release 属于实例；
但 `dcctl upgrade` 现在会读取并说明集群使用的 Operator，能区分版本时拒绝，无法区分时警告。
:::

保证滚动安全的机制：

- **先增加，再终止。**Deployment 默认使用 `RollingUpdate`，`maxUnavailable: 0`、`maxSurge: 1`。
  新 Pod 必须**先**通过 `/readyz` 就绪探针，旧 Pod 才移除，滚动期间容量不下降。
  四个功能区改用 `strategy: Recreate` 和单副本，因为同一时间只能一个 Pod 服务：
  `event-processing`（规则引擎单写入者）、`mcp`（客户端会话位于建立它的 Pod）、
  `sparkplug-ingest`（每 Pod 一个 Sparkplug Host）和 `lwm2m-ingest`（每 Pod 一个 CoAP/UDP socket）。
  它们先停止所有旧 Pod，再启动新 Pod，滚动有意存在短暂间隙；chart 拒绝 `Recreate` 配合多副本。
- **优雅关闭和连接排空。**Pod 被要求终止时，先报告“未就绪”，让 Service 不再路由新请求，
  等待短暂排空窗口使变化传播，再完成进行中的工作并关闭。
  用 `shutdownDrainSeconds` 配置窗口，默认 `5`；须安全地低于默认 `30` 的 `terminationGracePeriodSeconds`。
  两者共享一个预算，服务会检查：排空最多占宽限期的**一半**，因为窗口只负责等待，
  完成请求、排空代理消费者、关闭数据库池都在它之后发生，kubelet 到期无论是否完成都会发 SIGKILL。
  过大窗口会在服务启动时（以及 `dcctl bootstrap` 安装前）拒绝，而非等 Pod 已关闭时才发现。
  设置 `shutdownDrainSeconds: 0` 可跳过排空，适合没有 Service 需退出的单实例运行。
- **协调 Schema 迁移。**服务在数据库级锁下运行迁移，多副本同时启动时恰好一个执行迁移，
  其他等待，没有竞争和重复 DDL。

:::tip 生产环境至少运行两个副本
要在滚动期间持续提供服务，每个支持多 Pod 服务的功能区使用 `replicas: 2` 或更多，让滚动始终有存活 Pod 处理流量。
单副本替换时仍有短暂间隙。可全局设置 `--set replicas=2`，或逐区设置 `functionalAreas.<area>.replicas`。
上述四个单 Pod 功能区是例外：`mcp`、`sparkplug-ingest` 和 `lwm2m-ingest` 在任何策略下都拒绝多副本；
`event-processing` 只接受第二副本作为热备，并须同时设置 `strategy: RollingUpdate`，否则渲染失败并说明原因。
多副本功能区自动渲染 `PodDisruptionBudget`，使节点排空无法一次驱逐全部副本。

速率上限由各副本独立执行，所以两个 `event-sources`、`outbound-connectors` 或 `ai-inference` 副本，
最多可接受租户上限的两倍。参见[治理](../concepts/governance.md#per-replica)。
:::

### 事件在代理上的编码格式 {#event-wire-format}

设备发送的每个事件都会以消息形式两次经过代理，写入保留的流：一次是接收时的原样，一次是针对其设备解析之后。实例配置中的 `infrastructure.messaging.wireFormat` 决定这些消息的编码方式：

| 取值 | 编码 |
| --- | --- |
| `compact` | **自 `v0.24.0` 起为默认值。** 每个时间以纳秒计数表示，每个设备凭据的封印以二进制表示。每条消息约小三分之一，即每个事件占用更少的代理磁盘、网络和保留容量。 |
| `legacy` | 每个时间以文本表示，每个封印以文本形式表示，与 `v0.22.0` 及更早版本写入的字节完全相同。`v0.23.0` 默认写入此格式。 |

其他任何值（包括 `Compact`）都会被拒绝：服务不会启动，其日志会指出该键。它属于挂载的配置，与[日志级别](./observability.md#the-log-level)相同，设置方式也相同。

- **自 `v0.23.0` 起的每个版本都能读取两种格式。** 升级前以 `legacy` 形式写入的消息仍保留在流中，照常读取，包括对检测规则在升级前开始的时间窗口所做的回放预览。
- **请经由 `v0.23.0` 升级，不要从 `v0.22.0` 或更早版本直接升级。** `v0.22.0` 及更早版本只能读取 `legacy`：这些版本上的服务会丢弃 `compact` 消息，或将其作为失败消息搁置，因此从这些版本直接滚动升级到写入 `compact` 的版本，会丢失新旧 Pod 同时运行期间写入的事件。请先将每个实例升级到 `v0.23.0`，等所有 Pod 都运行该版本后，再升级到之后的版本。使用 chart 安装时，也可以在升级期间设置 `legacy`，待所有 Pod 都完成滚动后再移除。`dcctl` 没有设置它的选项。
- **回滚到 `v0.23.0`** 在编码格式方面无需任何操作：它能读取之后版本写入的 `compact` 消息。
- **回滚到 `v0.22.0` 或更早版本**前，需要先设置 `legacy`，并等消费者处理完流中所有 `compact` 消息。

### 事件信封 {#event-envelopes}

事件信封把同一租户的多个事件放进 resolved-events 流（对于原样接收的事件则是 inbound-events 流）中的一条消息，而不是每个事件一条消息，从而减少代理为每个事件所做的工作。它由两个设置控制，**两者默认都关闭**：`infrastructure.messaging.envelopes.resolved`（device-management 把已解析的事件写成信封）和 `infrastructure.messaging.envelopes.inbound`（event-sources 把入站事件写成信封，最多等待 `inboundLingerMillis` 毫秒，默认 5，最大 10，以等待繁忙租户的第二个事件）。在值文件的 `instance.config.infrastructure.messaging.envelopes` 下设置，参见[调优实例](./tuning-an-instance.md)。读取不是开关：自 `v1.1.0` 起，无论设置如何，所有服务都同样读取信封和单事件消息；设置只决定服务是否写入信封。下面的每条规则对其中任一个以及两者同时适用。

- **何时可以安全开启。** 实例的每个 Pod 都运行 `v1.1.0` 或更高版本之后，而不是之前。较早版本的 Pod 无法读取信封，会将其作为失败消息搁置，其中的事件对该 Pod 而言即告丢失。请先升级，等所有 Pod 都完成滚动，再设置该值。
- **检测引擎如何处理重复。** 在少数情况下（例如重试期间确认丢失），同一个事件会两次进入流。事件存储和设备状态本来就能吸收这种情况。该值开启时，检测引擎还会记住约过去十分钟代理时间（平台自身的重新投递跨度）内它已应用的每个事件的标识，跳过第二份副本，并在 `detect_duplicate_events_skipped_total` 上计数。该计数持续不为零，说明上游有东西在重复存储事件。该值关闭时，检测引擎不保存这份记忆，其开销和行为不变。标识与事件存储使用的相同，因此同一设备在同一纳秒的两次完全相同的读数，在两处都只计一次。
- **开销。** 在约每秒 20,000 个事件时，内存保存约 1,200 万个标识，约 540 MB（外推值），仅在检测主节点上（备节点接任时才构建）。实测在每秒 6,000 个事件时增加约 190 MB，在每秒 12,000 个事件时增加约 300 MB，每个标识约 45 至 55 字节；在每秒 5,000 个事件时预计约 150 MB。开关开启时，请按[服务规格](./bootstrap.md#service-sizing)中的说明为 `event-processing` 配置内存。超过约每秒 25,000 个事件时会触发上限，保存的时间不足十分钟（每秒 100,000 个事件时约 2.7 分钟）。重启或更换主节点后，检测引擎会先重新读取流中最近十分钟的内容再继续，因此在繁忙的流上这一步耗时更长；它记录在 `detect_guard_prime_seconds` 和 `detect_guard_prime_events_total` 上，而 `detect_guard_prime_partial_total` 统计流已无法回溯那么远的次数。
- **不覆盖什么。** 如果副本在第一份之后超过十分钟才到达（例如入站消费者被重建并从头重新投递），检测引擎会第二次应用它，在计数类或窗口类规则中可能被计两次。
- **关闭。** 将该值设为 `false`。流中已有的信封会保留到过期或被消费，并仍会被读取。
- **迁移到低于 `v1.1.0` 的版本。** `dcctl upgrade` 会记录该值何时开启，并在关闭时记录入站流和已解析流中最新消息的位置。迁移到低于 `v1.1.0` 的版本会在以下情况被拒绝：该值仍处于开启状态；任一流仍保留关闭之前的消息；缺少关闭时间的记录（请在当前版本再运行一次 `dcctl upgrade` 来生成）；以及在流的抽样中发现信封（每个流的最旧保留消息和最新的 256 条，这也能发现在 `dcctl` 之外被更改的设置）。当它无法检查，或目标不是发布版本标签时，同样会拒绝。不改变版本的运行永远不会被拒绝。`--allow-envelope-downgrade` 会在给出警告的前提下跳过拒绝：较早版本上的服务会将信封作为失败消息搁置，其中的事件对该服务而言即告丢失。

## 从较早版本升级 {#pre-declaration-recreate}

<a id="v090-baseline-squash"></a>
<a id="v0100-event-key"></a>

由 **`v0.16.0` 或更早版本**初始化的实例无法升级到之后的版本。`dcctl upgrade` 会直接拒绝而不是尝试，拒绝不会改动任何内容：Helm release、Operator 和每一行数据都保持原样。更早的两个无法原地到达的版本同理：`v0.9.0`（用一个冻结基线取代每个服务的迁移链）和 `v0.10.0`（事件表换用新的主键）。旧到需要它们的实例，都低于这条界线。

`dcctl bootstrap` 会记录一份**声明**，这是集群范围的对象，说明实例是什么：它的 profile、拓扑、暴露方式和功能领域。`dcctl upgrade` 读取它来决定部署什么。直到 `v0.16.0` 的各版本都没有写入声明，所以无可读取，拒绝信息也会这样说明：

```
instance "devicechain" IS in this cluster — named by the DeviceChain Helm releases in this
cluster — and it carries no declaration, so it was built by a release older than the one
that began recording them.
```

没有兼容层，`v1.0.0` 之前也不会有：事后编造的声明，等于在运行中的实例上套用猜测。如果之后的版本提高了这条界线，它的发布说明会写明。

**要升级到之后的版本，请重建实例及其所在的集群：**

```bash
# Export anything you need first — this discards the databases.
dcctl destroy local devicechain --without-state   # removes the instance; the old cluster goes next
kind delete cluster --name devicechain     # and the cluster the older release prepared
dcctl install local                        # prepares a fresh cluster
dcctl bootstrap local devicechain
```

对于通过 `--kube-context` 访问、`dcctl` 从不删除的集群，也要把该 `--kube-context` 传给 `destroy`，用创建它的工具重建集群，并同样传给 `install` 和 `bootstrap`。`dcctl upgrade` 拒绝时会打印这套步骤。

`dcctl` 现在把本地状态保存在 `~/.devicechain/instances/<instance>/` 下。较早版本保存在 `~/.devicechain/<instance>/`，新的 `dcctl` 不会读取、列出或删除它，所以 `destroy` 会根据实例名推断集群，并且需要 `--without-state`。实例删除后，请自行删除旧目录（`rm -rf ~/.devicechain/<instance>`；其中以明文保存基础设施状态），并且不要动 `~/.devicechain/escrow/`：根密钥托管文件存放在那里，仍可打开该实例的数据库备份（参见[灾难恢复](./disaster-recovery.md#after-destroy)）。

:::caution 先导出：重建丢弃数据
[销毁保护](#data-durability)只保护普通 helm 操作，不保护有意 destroy。
有需要的遥测、设备定义或仪表盘，开始前导出。
:::

当你升级到记录声明的版本后，就恢复为普通的原地升级。

## 近期版本 {#recent-releases}

最近三条发布线的完整说明按从新到旧排列。同一发布线内，补丁版本的说明位于其所修补版本的说明之前。

### v1.13.0 — 控制决策在影子模式下记录，意图的变化可以持续跟踪 {#v1130-upgrade}

#### 升级到 v1.13.0 前 {#v1130-before-upgrade}

- **内部服务令牌签发现在默认强制执行权限上限。** `functionalAreas.user-management.serviceTokenCeilingMode` 现在默认为 `enforce`：对于超出调用方权限上限、请求通配权限或来自未知调用方的共享密钥服务令牌请求，user-management 会以 HTTP 403 `SERVICE_TOKEN_CEILING_VIOLATION` 拒绝，且不签发令牌。所有 DeviceChain 服务（包括 v1.12 的服务）都在各自的上限之内，因此标准实例升级无需任何准备。如果还有其他组件使用实例的共享密钥签发令牌（修改过的服务，或以其他名称复制的功能区），请先在 v1.12 上检查 `devicechain_usermanagement_service_token_checks_total{caller,verdict}`：`over_ceiling`、`wildcard` 或 `unknown_caller` 的任何增量都是 v1.13 会拒绝的签发请求。如需保留 v1.12 的行为，请在 values 覆盖文件中将该值设为 `observe`。已显式设置该值的实例会保留原有设置。
  - 该模式（`observe` 或 `enforce`）现在是运维人员可调整的值，`dcctl bootstrap` 和 `dcctl upgrade` 会在 `--values` 覆盖文件中接受它，而不再拒绝该文件。
  - 如果 dcctl 的覆盖值文件包含 `functionalAreas.user-management.serviceTokenCeilingMode`，请将其显式设置为 `observe` 或 `enforce`。空值或 `null` 现在会使命令在修改实例前停止。
- **共享 PostgreSQL 连接预算。** 使用 `dcctl` 升级时，请为每个实例额外预留三个连接。滚动部署屏障为并发运行的运维命令预留两个连接，并为注册器账号预留一个连接。
- **在升级期间添加 device-state。** 向现有实例（包括 `ingest-only` 实例）添加 device-state 时，请将 `projection.deviceAffinity` 保持为 `off`。升级时，亲和性初始化钩子要求 device-state 已完成预配，以便旧版 user-management Pod 在滚动更新期间继续清除租户数据。
- **现在可以按租户层级设置 GraphQL 订阅上限。** 所有 Pod 升级后，可通过管理 GraphQL API 在层级设置中将 `subscriptionsPerTenant` 设为正整数。实例设置 `infrastructure.graphql.maxSubscriptionsPerTenant` 已弃用，仍为未设置上限或查询失败的情况提供回退值。内置回退值为 20,000。查询失败会写入日志并计入 `devicechain_graphql_subscription_allowance_failures_total`。启用 Helm Chart 告警后，如果共享占用存储不可用，副本改用本地计数接受订阅时，`GraphQLSubscriptionAdmissionUnshared` 会发出告警。
- **滚动升级期间的命令批次。** 滚动升级期间，如果 v1.12 命令下发副本首次在命令批次请求中重用迁移前准备的数据库语句，可能会返回 `cached plan must not change result type`。请使用相同的令牌重试该批次，或将请求发送到已升级的副本。令牌可确保操作的幂等性。
- **已知问题：每个 device-management 部署持续摄入超过每秒约 14,000 个事件的能力尚未验证。** 在 1.12.0 版本中，每个摄入的事件都通过一次单独的数据库查询对照设备的当前令牌进行检查，在我们的测量中，这将单个 device-management 部署限制在每秒约 14,000 个事件。在 1.13.0 版本中，同一时刻等待的检查共享一次读取（参见[新增内容](#v1130-whats-new)），消除了大部分数据库开销，但尚未在实际部署中验证能否持续承载每秒 20,000 个事件。在验证之前，如果预期持续速率超过每秒 14,000 个事件，请按照 1.12.0 版本的方式规划容量。
- **已知问题：在集群化代理上，消费者切换主节点时 `dcctl backup` 可能失败。** 在集群化代理上，如果恰好有消费者正在切换主节点（例如代理 Pod 重启期间），`dcctl backup` 可能失败并报错 `snapshot status: 500 failed to get consumer state`。不会丢失任何数据；再次运行备份即可。下一个版本会自动重试。

#### v1.13.0 新增内容 {#v1130-whats-new}

- **控制决策在影子模式下记录。** 命令入队、命令分发、活动触发以及已提交的属性写入，都会在实际结果之外记录控制准入决策。记录默认开启，所有租户继续使用影子模式，因此不会拒绝任何操作。可用时，系统会在命令分发前刷新分发证据，并对证据缺失或过期的分片发出告警。无法验证写入时的证据时效性时，属性写入会记录为未知决策。
  - 发起保留的一方自己的命令批次和重试，在该保留覆盖命令时现在会记录 `WOULD_REFUSE`。
  - 平台管理员可以在管理 GraphQL API 中查看和更新实例的默认控制准入模式。默认模式为 `SHADOW`。平台记录控制声明的判定结果以供审核，设备配置写入和命令下发照常进行。如果实例策略包含不受支持的模式，管理 GraphQL API 会返回错误。
  - 日志最多保留七天，达到存储上限后不再记录新的证据。在共享数据库分片上，每个租户最多可保留 100,000 条影子模式凭据。租户达到上限时，日志会先检查该租户历史记录中是否有已过期的凭据，再决定是否丢弃新凭据。
  - 带截止时间的请求会预留其中一部分时间用于命令入队。如果在读取到新的证据之前时间耗尽，日志会记录 `BUDGET_EXHAUSTED`。活动恢复时会保留创建批次时记录的判定和写入者。
  - 命令投递会在每条排队命令的派发裁决过期之前刷新它，因此仍然有效的保持会记录为拒绝，而不是 `WOULD_DEFER` / `VERDICT_EXPIRED`。如果裁决无法及时刷新（例如排队命令积压很多或设备管理响应缓慢），派发仍会记录为推迟，这是安全的结果。对于曾经设置过保持的租户，命令投递的每个副本会针对每条排队命令大约每秒从设备管理读取一次声明证据。
- **意图事件源（预览）。** 通过 GraphQL 或 MCP 工具 `list_intent_events` 拉取生命周期、评估状态和所有者资格的变化。使用 `dcctl intent status TOKEN --watch` 跟踪意图。事件源支持最多七天的历史重放，并可在 24 小时内恢复读取。
  - `dcctl` 会预配游标密钥，并在还原关系数据库后更换密钥。还原后请重新开始读取事件源。若通过 Helm 直接安装，请在实例命名空间中创建名为 `dci-<实例>-automation-intent-events` 的 Secret，将随机生成的 32 字节密钥以十六进制格式存入 `intent-event-keys`，并在升级时保留此 Secret。
- **意图配置计数（预览）。** 使用 GraphQL、`dcctl intent counts` 或 MCP，比较已发布意图中设备组或当前配置文件分组的期望记录与最近接受的配置报告。计数在十分钟后过期。观测不可用时，可显示单独标注的最后一次成功快照。
- **面向助手的意图计划和意图技能（预览）。** MCP 服务器新增 `list_intent_plans`，按页读取一个意图已记录的影子评估，使用调用者自己的令牌，所需的 `intents` 范围和 `intent:read` 权限与其他意图工具相同。计数来自期望配置记录，未读取的计数返回为 null，而不是零。两个新技能使用意图工具：`intent-shadow-review` 说明一个已发布的意图会更改什么以及是什么阻止了它，`draft-intent-spec` 写出一个意图文件，由人用 `dcctl intent` 预览、创建和发布。二者都不能更改意图。
- **滚动部署屏障（预览，休眠）。** 使用 `dcctl rollout-fence status --instance ID` 查看各功能区的协议最低级别、进程证据和升至下一级的阻碍。使用 `--output json` 或 `-o json` 获取 JSON 输出，其中提供稳定的原因代码和独立的消息字段。命令成功时退出码为 0，操作失败时为 1，参数无效时为 2。目前没有任何功能读取协议最低级别，提升最低级别的命令处于隐藏状态。实例的运行方式与之前完全相同，上一版本的 Pod 可在其旁边照常运行：`dcctl bootstrap` 和 `dcctl upgrade` 只创建屏障的数据库账号，不会在实例数据库中创建任何对象。首次提升时才会创建屏障的表和数据库例程，且前提是已不再有上一版本的 Pod。在此之前，状态命令会显示屏障尚未激活。
  - 状态命令可识别同一 Pod 内重启前已确认退出的容器，也可识别任何控制器留下的已终止 Pod。命令会检查替换实例自身的心跳，并以数据库快照的时间判断心跳是否有效。
  - 提升协议最低版本时，状态命令会显示待处理的纪元和目标版本。重试隐藏的提升命令会继续处理同一纪元。如果数据库写入保护尚未确认该纪元，命令会返回退出码 6。
- **每个事件的令牌检查减少了数据库开销。** 在 v1.12 中，device-management 会对每个入站事件检查设备是否仍持有其令牌，每个事件单独读取一次数据库。在每秒 20,000 个事件的负载下，该检查约占 device-management 一半的 CPU，并使关系数据库负载翻倍，导致参考性能配置下的持续吞吐量被限制在每秒约 14,000 个事件。现在每个事件仍会被检查，且所依据的读取在事件到达之后才开始，但同一时刻等待的检查会共享一次读取，因此在负载下 device-management 发出的语句数量大幅减少。已删除设备的事件仍会像以前一样被拒绝；不缓存任何结果。
- **通过 dcctl 查询设备令牌隔离状态。** 使用 `dcctl device token-quarantine <token>` 查询 `recover-token` 所需的删除代次，以及已知的最早常规重用时间。GraphQL 的 `TOKEN_QUARANTINED` 错误也会在可用时提供删除代次，并继续提供 `availableAt` 重试时间。
- **删除设备后，证书退役仍然有效。** 即使设备已删除且其令牌隔离期已结束，同一租户也无法使用已退役的设备证书重新注册。请使用其他证书重新注册。
- **设备状态将较长的 STRING 读数存入独立表。** 超过 1024 字节的最新读数会将文本存入独立表。设备连续上报不断变化的文本（上限为 4096 字节）时，主读数表无需重写 PostgreSQL 的 TOAST 数据。重复上报相同的长文本时，已存储的文本保持原样，最新读数的时间戳仍可更新。每次上报都变化的文本仍会每次写入，只是改为写入独立表，因此请像以前一样规划其存储。GraphQL、MCP 和仪表板继续返回完整文本。滚动升级期间，运行 v1.12 的设备状态 Pod 可以读取新的存储布局。在 v1.13 中，如果读数引用的文本缺失，或文本摘要与读数记录的摘要不一致，查询将返回错误。
- **device-state 的跨批次合并默认保持关闭。** `projection.coalesceWindowMillis` 的默认值仍为 `0`。在持续负载测量中，合并窗口没有减少每个事件的数据库写入，反而接纳的事件更少，因此默认值保持不变。
- **不活跃扫描不再与 device-state 写入方发生死锁。** 在事件负载很高时，将静默设备标记为离线的定期扫描偶尔会与一批 device-state 写入形成锁环，PostgreSQL 会在停顿一秒后中止其中之一（device-state 日志中出现 `deadlock detected`）。现在扫描按照与写入方相同的顺序获取行，因此不会再形成锁环。无需任何操作：升级期间仍在运行的旧 device-state Pod 在被替换之前，其扫描保持原有行为。
- **device-state 亲和性：基础已就绪，默认关闭。** 本版本在 `projection.deviceAffinity` 开关之后提供 device-state 单写入者设备亲和性的第一部分，该开关保持为 `off`。关闭时一切照旧：device-state 的服务方式与之前完全相同，新增的表以空表创建且不会被使用，也不会新增消息代理权限、数据库登录角色、Secret 或初始化作业。请在 v1.13 中保持 `off`：不支持在 `on` 模式下提供服务。处于 `on` 的 device-state Pod 会验证其数据库登录角色和消息代理数据流，然后拒绝提供服务，因为本版本尚未包含按存储桶划分的写入器。将现有实例迁移到亲和性模式也尚不可用。开启后已就绪的部分包括：`dcctl`（或 operator）分别创建运行时和架构所有者的数据库登录角色及 Secret，device-state Pod 自身不会预配这些，Helm 在启动 device-state 前运行所有者的初始化作业；中继按源顺序将每个已解析事件路由到 16 个存储桶数据流之一，若记录在写入检查点之前消失，则以 `ProjectionRelaySourceDataLoss` 停止该源（只有已记录的租户擦除才允许越过缺口）；删除租户时通过实例的数据库登录角色阻止写入并清除 device-state 数据；JetStream 容量预检会计入存储桶数据流。对于自行管理的消息代理，可运行 `dcctl broker permissions --instance-id <id> --device-state-affinity` 输出亲和性权限，且该代理的 `max_payload` 需比已解析事件流的最大消息大小至少高 1 KiB。向现有实例添加 device-state 时，请参阅[升级前](#v1130-before-upgrade)。
- **大型租户的批量变更就绪检查速度提升数倍。** 在租户的意图可以批量变更设备之前，device-management 会检查是否残留已删除设备的设备属性。该检查现在一次性将租户的属性与租户的设备进行比对，而不再为每一行属性单独查找设备，因此拥有 500,000 台设备的租户在我们的测试中可在一秒内得到结果，而不是耗时数秒并触及就绪检查的时间上限。此次升级会在设备表上新增一个索引，构建过程不会阻塞写入。
- **大型静态分组在导入后即可立即作为目标。** 舰队目标快照和分组命令的目标分页现在分两个简单步骤读取静态分组的成员（先读取分组的成员 ID，再读取这些设备），而不再使用一条组合查询。此前，批量导入的数万台设备的分组如果在数据库刷新表统计信息之前就被作为目标，可能得到一个将每台设备与每条成员关系逐一比较的查询计划，导致快照或命令永远无法完成。分页内容、顺序和游标均保持不变。
- **设备配置文件的能力角色（预览）。** 可以在配置文件草稿中将照明能力绑定到已声明的配置键和指标。发布时会将绑定固定在该版本中，回滚时会恢复所选版本的绑定。可通过 GraphQL 查询设备当前生效的配置文件版本及其绑定。所有设备管理服务副本升级完成后，在设备管理服务配置中启用 `profileCapabilitiesEnabled`，并在租户的语义上下文中启用 DeviceChain 照明词汇包。
- **MQTT 捕获计量跟踪已观察到的主节点变更，无法界定的事件会明确报告。** 在故障开放模式下，采样器观察到的捕获流主节点变更前后的捕获缺口现在作为一个事件从开始跟踪到结束，并会报告中断；当检查点支持时还会给出估算值。估算无法界定其丢失的事件会以未估算结束，并触发 `MqttCaptureGapUnestimated`。该计量只测量捕获主节点变更前后的丢失：没有主节点变更时捕获停止存储，或在变更 30 秒之后才停止，都不会被估算。启用 `infrastructure.nats.mqttFailClosed` 后，QoS 1 接入可避免这种捕获缺口。
  - 每个代理账户由一个采样器在读取失败时保留选举前的检查点，并在租约移交后恢复尚未结束的事件。现有计数器 `devicechain_eventsources_mqtt_capture_gap_estimated_total` 继续累计保守下界。Ingest 使用独立的 `devicechain_eventsources_mqtt_capture_gap_incident_sequences` 时间序列展示最近一次已提交事件的下界、中点和上界。Event-sources 正通过集群化代理提供服务且故障开放计量连续五分钟失去覆盖时，`MqttCaptureAccountingUncovered` 会发出告警。
  - 捕获流主节点变更后若恢复始终无法稳定（最常见于代理过载时），过去会在没有估算、也没有告警的情况下结束。现在会触发新的 `MqttCaptureGapUnestimated` 告警，在 Ingest 仪表板上显示为没有估算的事件，并导出 `devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds`；如果变更后有可用的读取，还会在 `devicechain_eventsources_mqtt_capture_gap_unestimated_observed_sequences` 中导出观测到的缺口。每个这样的事件在记录时还会使 `devicechain_eventsources_mqtt_capture_gap_unestimated_total` 加一，告警读取该计数器，因此开始很久之后才结束的事件也会告警。恢复判断现在也能容忍捕获延迟像变更前那样波动，因此以这种方式结束的事件会更少。
  - 事件稳定后，在新选出的主节点应用其尚未完成的写入期间还会继续收窄 30 秒；`devicechain_eventsources_mqtt_capture_gap_estimated_total` 和 `MqttCaptureGapSuspected` 现在采用最终下界，大约在变更后 30 秒更新。
  - 代理断开连接或采样器交接若漏掉了捕获流主节点的选举，本身也被当作一次事件：有检查点包住时给出估算，MQTT 存储在此期间没有存储任何消息时记为零，其余情况报告为 `advisory_interrupted`。空闲代理上选举前没有检查点的情况（例如升级后的最初几分钟）会记为零，而不再告警。
  - 已稳定的事件如果缺口超出其自身上界且 10 秒后仍未回落（捕获在使其稳定的读取之后停止了存储，或落后超过 10 秒且尚未追上），将以未估算结束，原因为 `deficit_grew`，而不是按其下界计入。报告的上界绝不会低于采样器读到过的缺口。
  - 恢复证据不可用的事件会报告为未估算，而不是记为零。代理过载时，读取主节点变更前的检查点时捕获可能已严重落后，变更之后的读取便会使缺口低于该检查点，就好像捕获存储的消息比 MQTT 存储接受的还多。如果某次读取使缺口低于检查点，且低出的幅度超过了捕获延迟此前的波动范围，该读取即不可用。当恢复期间的每次读取都不可用，或在估算收窄期间有一次读取不可用时，事件以未估算结束，原因为 `recovery_unusable`，不报告观测到的缺口，并触发 `MqttCaptureGapUnestimated`。
  - 采样器交接时仍在收窄的已稳定估算会继续收窄并被计入。交接期间的时间段在无法界定时仍报告为 `advisory_interrupted`。
  - 从 v1.12 滚动升级到 v1.13 期间，旧版 Pod 计数器增加或已提交事件的下界为正均可触发 `MqttCaptureGapSuspected`。请将查询限制在单个实例的命名空间内。升级期间可用 `max(increase(devicechain_eventsources_mqtt_capture_gap_estimated_total[15m]))` 作为保守的缺口信号。多个 Pod 可能上报同一事件，因此混合版本时段无法得到去重后的累计总数。对于完全位于升级之后的时间窗口，使用 `sum(increase(devicechain_eventsources_mqtt_capture_gap_estimated_total[15m]))` 汇总历任租约持有者的计数增量。
- **MQTT 突发负载测试。** 模拟器报告完整和未完成的突发批次数，并将 `--min-offered-ratio` 同时用于完整批次占比和总体负载。在预配设备之前，模拟器会拒绝无效的突发设置。如果任何 device-state 抓取目标在测量窗口内的任一计数器不足两个样本，则不提供可选的投影比率。
- **边缘代理启动时最多等待其内嵌代理 30 秒。** 代理在内嵌代理上首次创建流时会同步写盘，在较慢或繁忙的磁盘（例如较慢的 SD 卡）上，耗时可能超过此前 5 秒的限制，导致代理在启动时以 `bootstrap capture stream: context deadline exceeded` 退出并反复重启。内嵌代理的 JetStream 调用现在允许 30 秒。无需更改任何配置。磁盘比这更慢的设备仍会以相同的错误无法启动。
- **失败事件重放保持锁定关闭。** 本版本为重新设计的失败事件重放提供基础设施：一个按租户划分、由实时接入与重放共享的读数预算（保存在 event-management 数据库中），以及接入服务用于使用该预算的独立认证连接。该功能处于休眠状态，本版本中没有任何方式可以启用它：所有激活请求都会被拒绝，接入继续沿用现有的速率限制，失败事件重放与 v1.12 一样仍不可用。升级会为该预算新增空的 event-management 数据表，无需更改任何配置。
  - 本版本还包含一条告警，用于发现消息代理持续拒绝专用重放解析连接权限的情况。在重放保持锁定关闭期间，该告警不会有任何报告。
- **`fleet:export-evidence` 已预留。** 租户权限 `fleet:export-evidence` 现已加入权限词汇表，角色可以包含该权限。它预留给后续版本的预览功能“批量变更签名证据导出”，在本版本中不授予任何能力。现在加入它，是为了在启用该功能的升级过程中，所有副本都能接受包含该权限的角色。
- **消息流恢复：实验性，本版本不受支持。** `dcctl` 包含实例消息流恢复功能的最初部分，由 `DCCTL_EXPERIMENTAL_STREAM_RESTORE=1` 控制。未设置该变量时没有任何变化：恢复不会触及消息流，隐藏的 `dcctl backup --checkpoint` 选项也会被拒绝。该实验路径未被记录为恢复流程，尚未通过灾难恢复演练，并且在恢复消息流后仍会拒绝恢复实例运行，因为它所需的一项保护措施尚未构建。请勿在您依赖的实例上使用。请继续按备份文档所述恢复数据库和根密钥托管文件。

### v1.12.0 — 已发布的意图在影子模式下评估，设备状态写入在持续负载下更稳定 {#v1120-upgrade}

#### 升级到 v1.12.0 前 {#v1120-before-upgrade}

- **实例根密钥现在使用专用 Kubernetes Secret。** `dcctl upgrade` 会在滚动更新工作负载前将现有密钥复制到 `dci-<id>-root-key`。在 v1.12 中，需要该密钥的功能域会同时挂载专用 Secret 和完整的 `instance` 文档，使 v1.11 Pod 能在滚动升级期间重启。v1.12 程序优先使用专用 Secret。使用共享配置且无需根密钥的功能域会挂载 `instance-runtime`。等到所有受支持的升级来源版本均可读取专用 Secret 后，后续版本会将需要根密钥的功能域切换到不含该密钥的配置文档。若自行管理 Secret，请将原有的 base64 编码密钥写入 `dci-<id>` 命名空间中 `dci-<id>-root-key` 的 `rootKey` 条目，并设置 `instance.existingRootKeySecret=dci-<id>-root-key`。请在 `instance` 中保留同一密钥。若也自行管理 `dci-<id>-config`，请在 `instance-runtime` 中提供去掉 `infrastructure.secrets.rootKey` 的实例 JSON 副本，并将 `instance.existingSecretChecksum` 设为该副本的 SHA-256 摘要。
- **保留实例已部署的根密钥。** Chart 需要连接到集群才能比较已部署的密钥副本。Argo CD、`helm template | kubectl apply` 和客户端 `--dry-run` 都会跳过这项检查。Chart 和 dcctl 创建的专用 Secret 不可变，因此即使应用的是离线渲染的清单，Kubernetes 也会拒绝修改其中的密钥。请使用 dcctl 或连接到集群的 Helm 从内联密钥切换到外部根密钥 Secret。离线切换可能会删除 v1.11 Pod 所需的旧版副本。如果实例配置仍由 Helm 管理，请保留原来的内联值。请从自行管理的 `instance-runtime` 文档中移除 `infrastructure.secrets.rootKey`，并从无需根密钥的功能区的 `extraEnv` 中移除对专用密钥或旧版 `instance` 条目的引用。如果已部署的两份密钥不一致，托管验证将拒绝确认可恢复性。
- **重用已删除的设备令牌。** 使用最近删除的令牌创建或自动注册设备时，可能返回 `TOKEN_QUARANTINED`。清理任务核实当前保留设置并移除删除记录后，即可按常规流程重用令牌。启用严格 MQTT 交付时，保留期从排队消息处理完毕后开始计算。常规证书重新注册应在现有设备上重置证书。拥有设备写入权限的操作员可以申请提前恢复已删除的令牌，申请会记入审计日志。
  - 提前恢复令牌时，请提供 `deviceTokenQuarantine` 返回的删除代次。在 dcctl 中使用 `--deletion-generation`。恢复操作仍需等待会话关闭，若严格 MQTT 交付有要求，还需等待队列清空。
  - 提前恢复令牌后，系统会拒绝已删除设备的排队遥测数据，替换设备可在首次连接时同步配置。重置证书会保留令牌和密码凭据，关闭续订后仍会拒绝已退役的证书。
- **升级运行自动化区域的实例之前，请确认消息代理拒绝匿名客户端。** 该区域没有自己的代理登录凭据，因此依赖代理对每个客户端进行身份验证；在 v1.12 中，意图评估也依赖于此：如果某个 Pod 无法证明代理会拒绝不带凭据的连接，它就不会领取任何意图，也不会进行任何评估。`dcctl install` 和 `dcctl upgrade` 本来就会拒绝把自动化区域部署到未启用身份验证的代理上。请先运行 `dcctl doctor --instance ID`，确认 `broker-anonymous` 检查通过。滚动升级完成后，确认自动化区域的 Pod 均处于 Ready 状态，并使用 `max_over_time(devicechain_automation_broker_probe_total{result="open"}[15m])` 检查实例中每个 Pod 在最近 15 分钟内的最大值。任何大于零的值都满足 [`AutomationBrokerAcceptedAnonymousClient`](./alert-runbook.md#automationbrokeracceptedanonymousclient) 的触发条件。启用自动化区域的全新 `dcctl bootstrap`，即使使用 `--values` 覆盖配置或基于文件系统的对象存储，现在也能通过早期的 Chart 渲染检查，因此在该步骤出现的拒绝说明代理身份验证确实存在问题。
- **`device-state` 的默认投影写入器数量从每个副本 10 个降为 4 个。** 从未在 `device-state` 配置中设置 `projection.writers` 的实例，升级后每个副本会运行 4 个写入器，无需其他改动。升级前请检查你的配置是否设置了该值：显式设置的值会原样保留。如果你是按 10 个写入器来规划实例规模的，每个副本用于投影的数据库连接会相应减少。升级后，请在日常峰值负载下观察 `devicechain_devicestate_state_handoff_depth` 和实时状态的滞后。只有在测量过持续吞吐量和延迟之后，才应调高 `projection.writers`：在持续负载测试中，10 个写入器会因等待相同的设备行而积压，吞吐量骤降，而 4 个写入器在两个副本上保持了每秒 20,000 个事件。该值必须小于 `rdbConfiguration.maxOpenConnections`。
- **从运维人员管理的配置 Secret 中删除 `infrastructure.messaging.failedEventReplay`。** 升级到 v1.12 前，请同时从 `instance` 和 `instance-runtime` 中删除此键，无论其大小写如何。即使值为 false，在滚动升级期间重启的 v1.11 Pod 也会拒绝此键。
- **为读取意图的角色和智能体授予 `intent:read`。** 没有任何内置角色包含 `intent:read`，每位成员默认获得的只读基线也不包含它；持有 `*` 的租户管理员已满足该要求。在 v1.12 中，读取 `Intent.status`（包括意图变更操作的响应）同样需要它，因此只持有 `intent:write` 的角色可以发布意图，但无法在结果中选取 `status`。请在升级前或升级后立即为读取意图的人员和工具（例如仪表板和 `dcctl intent list`）所使用的自定义角色添加 `intent:read`。对于通过 MCP 连接的 AI 助手，意图工具需要两项条件：客户端的授权同意必须包含新的 `intents` 范围（它独立于 `read-only`），并且已登录用户必须持有租户范围的 `intent:read`。现有 MCP 客户端保留其当前范围，不会自动获得 `intents`，因此必须重新授权才能使用这些工具。v1.11 的 user-management Pod 已识别该权限，因此授予它无需等待滚动升级完成。
- **已删除令牌的隔离时长。** 等待时间取决于摄取流的保留设置，默认最长约 21 天。`TOKEN_QUARANTINED` 响应中显示的重试时间是根据缓存的保留设置估算的。拒绝响应可能省略该估计时间。
- **已知限制。** 显式恢复令牌后，已删除设备在删除前发送的库存报告仍可能更新新设备的 OTA 库存。请等旧设备停止上报后再恢复令牌。
- 如果使用外部消息代理，请在升级 device-management 前应用各服务的最新服务权限。令牌隔离需要读取捕获流保留设置的权限。启用严格 MQTT 交付时，还需要确认消息队列已清空的权限。缺少这些权限时，已删除的令牌将被无限期隔离。

#### v1.12.0 新增内容 {#v1120-whats-new}

- **自动化区域的首次引导。** 使用 `dcctl bootstrap` 首次部署并启用自动化区域时，即使通过 `--values` 提供覆盖配置，或使用基于文件系统的对象存储，也能通过早期的 Helm Chart 渲染检查。
- **降低从未持有控制声明的租户的命令入队延迟。** 命令交付服务限制后台刷新，并可从发送请求时起最多复用证据两秒。证据过期后，如果命令入队还有可用时间，服务会向设备管理服务查询当前证据。如果在限时内无法获得回答，证据字段保持为空。运维人员可以监控刷新尝试次数、刷新结果、进行中的请求和缓存过期情况。在 v1.12 中，DeviceChain 记录控制声明，仅供观察。强制执行已禁用。
- **平台看板新增 Database pools 行。** 它展示每个服务的连接池：使用中的连接与上限的对比、饱和度、调用方等待连接的频率和时长，以及因达到最大生存期而关闭的连接。参见[Grafana 看板](./grafana-boards.md)。
- **设备证书原地续期。** 调用预览版 GraphQL 变更操作 `setProvisioningProfileRenewal` 为证书注册配置启用续期。设备通过 MQTT 重新连接，出示到期时间更晚且使用相同通用名称、公钥和信任锚的证书。可为续期设置宽限期，也可在新证书首次获准连接时停用旧凭据。通过 GraphQL 或 `dcctl device credentials` 查看凭据和续期历史。密钥泄露后，撤销原始凭据也会撤销用该密钥续期的凭据。到期时间更晚的证书可以替代从未获准连接的替换凭据。已删除的凭据只能由操作员显式重新注册。滚动升级期间，待启用的凭据会被拒绝，直到新版本认证服务通过代理确认接入。提前停用旧凭据时，只会断开标记为该旧凭据版本的会话。旧版本认证服务建立的会话仍按原定时间过期。
- **实时设备状态支持可选的跨批次合并。** 将 `device-state` 的 `projection.coalesceWindowMillis` 设为正值，即可在单个副本上跨批次合并同一设备的事件，减少数据库写入。默认值为 `0`（禁用）。
- **`device-state` 每个副本的默认投影写入器数量从 10 个降为 4 个。** 在持续高事件速率下，更多写入器会争用相同的数据行，导致吞吐量骤降。显式设置 `projection.writers` 的实例会保留其配置值。大型实例在将该设置提高到 4 以上之前，应先测量持续负载下的吞吐量和延迟。
- **失败事件现在会记录主体类型、目标设备和处理阶段。** 使用 `dcctl events failed --provenance` 查看来源信息。滚动升级前或升级期间记录的失败事件可能缺少来源信息。这些记录显示为 `unknown`（未知）。
- **失败事件重放预览计划在后续版本中推出。** 本版本仅包含准备工作，重放功能尚不可用。仍可通过控制台或 `dcctl events failed` 列出并检查失败事件。
- **设备群状态汇总（Preview）。** `fleetStateSummary` 和 `dcctl bulk-change state` 按设备类型或按配置同步状态
  （`IN_SYNC`、`PENDING`、`REJECTED`、`NEVER_REPORTED` 或 `NOT_CONFIGURED`）统计设备群目标快照或设备组中的设备。
  配置同步状态把每台设备的上报与当前对它期望的修订进行比较，因此已应用较旧修订的设备计为 `PENDING`。
  超出分组上限的值会合计到 `otherCount` 而不是被丢弃，对具有受限范围的成员只统计它可以读取的设备。
  参见[设备群状态汇总](../reference/graphql-api.md#fleet-state-summaries)。
- **实例滚动更新状态。** 使用 `kubectl get dci` 查看工作负载的更新进度。缺少已启用功能域的 Deployment 会阻止实例就绪和升级完成。升级结果跟踪发生变化的修订版本，包括新目标取代正在进行的升级。固定版本的功能域可保留其版本，新的修订版本可以重试失败的目标版本。滚动更新完成后可用性下降会显示为降级。请求字面镜像标签 `mixed` 时，只有所有工作负载都运行该标签才算匹配。对于发布目录之外的标签，条件消息使用通用措辞，结构化状态仍会显示实际观测到的标签。
- **自动化区域会评估已发布的意图（预览）。** 每个自动化 Pod 每 15 秒认领到期的已发布意图并逐个评估，每个 Pod 同时最多评估两个。评估只读取 device-management（目标组的成员及其持有的值、意图的所有者是否仍符合条件，以及租户内是否可以启动批量变更），并把该意图将要执行的操作记录在自动化区域自己的数据库中。在此版本中，任何意图都不会对设备执行操作。
  - **未保持代理边界的 Pod 不会评估任何意图。** 在它无法证明代理会拒绝匿名客户端期间，每一轮都会被跳过：不认领任何意图，也不向 device-management 发出任何请求。评估会自行恢复。
  - **从 v1.11 升级期间**，v1.11 的自动化 Pod 不会评估任何意图：评估在此版本的 Pod 开始运行后才开始。在 v1.11 下发布的意图从那时起会被评估，无需重新发布。
  - **新增指标。** `devicechain_automation_intent_evaluations_total{outcome,code}` 按结束方式统计每次评估，`devicechain_automation_intent_reconciler_passes_total{outcome}` 统计各轮执行（`skipped` 表示所在 Pod 未保持边界的一轮）。`devicechain_automation_intent_seam_calls_total` 现在也统计评估发起的调用，对应操作 `page`、`preview`、`standing` 和 `readiness`。这些指标都列在指标参考的“自动化”一节中。
  - **启用自动化区域和 Chart 告警时会提供五条告警。** Prometheus 在最近 15 分钟内抓取到非零的匿名连接放行计数时，会触发严重告警 `AutomationBrokerAcceptedAnonymousClient`。`IntentReconcilerBoundaryNotHeld` 检测持续跳过评估轮次的 Pod。`IntentEvaluationClaimsLost` 检测反复丢失评估租约的情况。`IntentEvaluationsStalled` 检测评估失败次数超过完成次数的情况。[`IntentReconcilerBacklogged`](./alert-runbook.md#intentreconcilerbacklogged) 检测逾期评估持续积压的情况。这五条告警均见[告警手册](./alert-runbook.md)。
  - **自动化 Pod 启动时如果发现代理接受匿名客户端，会拒绝启动**（与之前相同），但会先以未就绪状态提供 90 秒的指标端口，使这次放行被抓取并触发 `AutomationBrokerAcceptedAnonymousClient`。随后它记录原因并退出。只要代理仍放行启动探针，Pod 就会继续重启。
  - 升级时，自动化区域的数据库会新增一列（`intent_runtime.status_epoch`）；该迁移只会添加这一列。保存评估的两张表 `intent_runtime` 和 `intent_plans` 在 v1.11 中以空表形式添加，从此版本起开始写入。
- **现在提供意图已记录的计划及其影子报告（预览）。** 自动化 GraphQL API 上的两个查询读取意图的评估所记录的内容。两者都需要 `intent:read`，不写入任何内容，也不向 device-management 发出任何请求。
  - `intentPlans(token, criteria)` 按从新到旧的顺序列出意图在其所有已发布版本中记录的计划：目标中按结果统计的设备、该意图将会创建的批量变更的规模，以及加入或离开目标的设备。只有当评估观察到的内容与上一次不同时才会记录计划。
  - `intentShadowReport(token, from, to)` 汇总以 RFC 3339 时间戳指定的时间窗口，包含 `from`、不包含 `to`（默认为当前时间）：记录的计划数、该意图将会创建的批量变更及其将包含的设备数、其状态按代码每次变为 `BLOCKED` 的次数、其保持每个状态的时长（各时长之和等于该窗口）、其所有者资格的每次变化，以及它已处于 `SHADOW` 的时长。无法解析或结束时间不晚于开始时间的窗口会以 `INVALID_WINDOW` 拒绝，包含该意图超过 20,000 条已记录的状态和生命周期变化的窗口会以 `WINDOW_TOO_LARGE` 拒绝。
  - 所有计数都来自期望记录：即 DeviceChain 为每台设备保存的配置，而非设备上报的内容。报告中的任何内容都没有在设备上执行。
  - **在 dcctl 中（预览）**，`intent status TOKEN` 显示当前评估状态和纪元，`intent plans TOKEN --page-number N --page-size N` 读取一页已记录的计划，`intent shadow-report TOKEN --from TIME [--to TIME]` 显示报告。三个命令都支持表格和 JSON 输出。
  - **从 v1.11 升级期间**，v1.11 的自动化 Pod 不提供 `Intent.status`、`intentPlans` 或 `intentShadowReport`，对引用它们的查询会返回字段未定义的错误。请在升级完成后重新查询。
- **现在提供意图的状态（预览）。** 自动化 GraphQL API 上的 `Intent.status` 报告已发布的意图如果执行操作将处于什么状态：一个状态（`SATISFIED`、`CONVERGING`、`PARTIAL` 或 `BLOCKED`）、在有原因时说明原因的代码、最近一次评估是否读到了所需的内容、意图的所有者是否仍符合条件，以及该状态所依据的评估（`plan`，在记录第一次评估之前为 null）：目标中的设备数量、其中有多少持有预期值、有多少没有、有多少无法接受该值、一次批量变更会包含多少台，以及有多少台加入或离开了目标。读取它需要 `intent:read`。在此版本中不会更改任何设备上的内容。
  - **所有计数都来自期望记录：** 即 DeviceChain 为每台设备保存的配置，而非设备上报的内容。偏离计数为 0 表示记录与意图一致，并不表示设备已经应用了它。
  - **没有可报告的内容时，`status` 为 null，** 而 null 绝不表示已满足。意图在草稿、已暂停或已退役期间没有状态；从发布、回滚或恢复的那一刻起，直到此后的第一次评估完成之前，也没有状态。
  - **无法读取目标的首次评估会被报告，而不是被隐藏。** 如果意图在发布、回滚或恢复后首次评估时无法访问 device-management，状态为 `BLOCKED`，代码为 `DEPENDENCY_UNAVAILABLE`，并且 `plan` 为 null，因为尚未记录任何评估。对于在记录任何内容之前就已知的其他状态，`plan` 同样为 null：`OBSERVATION_UNSTABLE`、`NOT_ACTIVATED`、`OWNER_NOT_QUALIFIED` 和 `OWNER_STANDING_UNKNOWN`。
  - **已记录的评估会被清理。** 每个自动化 Pod 每小时删除一次意图的已记录评估中超出最新 5,000 条的部分以及超过 90 天的部分。意图状态所依据的那次评估永远不会被删除，因此长时间没有变化的意图仍保留其状态。`devicechain_automation_intent_plans_pruned_total` 统计删除的数量。
  - **未测量的计数为 null。** 当目标被拒绝，或其设备数量超过意图的上限时，不会读取任何设备：按结果统计的计数为 null，而不是 0。
  - 被拒绝的目标仅以其代码报告。当较慢的意图被评估的频率低于其要求时，会设置 `effectiveIntervalSeconds`。
- **较大规模意图的兼容性（预览）。** v1.12 为自动化和设备管理服务读取较大规模的意图做好准备。v1.12 的准入上限仍为每个意图 10,000 台设备，从 v1.11 滚动升级完成后也适用。`automationInfo.limits.maxDevicesPerIntent` 报告准入上限。两个区域的所有 Pod 都能读取较大规模的意图后，后续版本才可提高上限。实例存入较大规模的意图后，请运行能读取该意图的版本。`dcctl` 会阻止切换到较早版本。
- **通过 MCP 读取自动化意图（预览版）。** 助手可以按生命周期状态列出意图，查看单个意图及其当前已发布版本号，读取版本历史，以及通过 `get_intent_shadow_report` 查询指定时间窗口内的影子报告。报告根据期望配置记录汇总意图原本会执行的操作。请启用自动化功能区，并为 MCP 客户端授权 `read-only intents`。调用方需要 `intent:read` 权限。
- **MQTT 捕获缺口估算。** 在故障开放模式下，Ingest 仪表板会显示捕获流主节点切换前后的序列缺口估算值。`MqttCaptureGapSuspected` 会在估算值增加时发出警告。
- **可选择对内部服务令牌签发强制执行权限上限。** `functionalAreas.user-management.serviceTokenCeilingMode` 默认为 `observe`，继续签发令牌并统计判定结果。切换到 `enforce` 前，在 GKE 流量观测和 v1.11 到 v1.12 升级演练期间，监测每个 user-management 副本的 `devicechain_usermanagement_service_token_checks_total{caller,verdict}`。确认每个调用方的 `within_ceiling` 计数都有增加，并排查 `over_ceiling`、`wildcard` 或 `unknown_caller` 的任何增量。证据表明合法调用方均未超限，且所有提供签发服务的副本均已运行 v1.12 后，再启用强制模式。该模式会拒绝未通过权限上限检查的请求，返回 HTTP 403 和 `SERVICE_TOKEN_CEILING_VIOLATION`。
- **影子模式意图评估（预览）。** 读取意图状态需要 `intent:read`，包括从变更操作的响应中读取。影子报告只统计评估确认符合执行条件的批量变更，并显示所保留日志的起始时间。滚动升级期间，如果 `dcctl` 访问的 Pod 支持意图 API 但缺少状态、计划或影子报告的预览字段，它会提示重试。
- **影子模式意图调度（预览）。** 在 PostgreSQL 上，已暂停和已退役的意图不再占用影子模式意图所需的评估名额。
- **批量变更检查在数据增长时保持有界，包括在 PostgreSQL 17 上。** 批量变更使用范围更小的 PostgreSQL 查询来检查就绪状态、准入和重试，减少其他租户的数据和已结算历史增长时这些检查所需的工作。

### v1.11.0 — 可以声明并预览意图，控制保持会记录其将拒绝的操作 {#v1110-upgrade}

#### 升级到 v1.11.0 前 {#v1110-before-upgrade}

- **`analytics.measurement_events` 新增一列：请检查所有使用 `SELECT *` 的消费方。** 该视图现在以 `text_value` 列结尾。用 `SELECT *` 读取该视图、或按位置映射列的 BI 工具、导出任务或脚本，在第一个已更新的 Pod 启动后会多看到一列；显式列出列名的查询不受影响，滚动升级期间仍运行上一版本的 Pod 不会改动这个更宽的视图。升级前，请把这类查询改为显式列出所需的列，或确认消费方能容忍末尾多出的一列。
- **禁用区域后的令牌签发。** 当 user-management 未配置任何区域凭据挂载时，其内部区域令牌端点现在返回 401，并将请求计为 `area="other",result="bad_credential"`。因此，仍使用已禁用区域旧凭据的调用方可能触发 `AreaMintBadCredentialsSustained`。如果已配置挂载，但凭据缺失、无法读取或无效，端点仍返回 503，且不增加计数器。调用方会继续重试，并在重新启用区域后恢复；滚动升级期间，旧 Pod 仍返回 503。
- **以写入协议默认值启动的连接不能再写入设备共享属性。** PostgreSQL 在连接启动时应用数据库级或角色级默认值，因此在 `devicechain.attr_protocol` 存在默认值期间打开的连接，在默认值被移除后仍会保留它，并且仍可以绕过写入协议写入设备的共享属性，即使批量变更的就绪查询和启动检查已经报告数据库重新安全。此次升级新增了第二个数据库防护：对于任何以由默认值（数据库、角色、客户端启动选项或服务器配置）设置的标记启动的连接，在其重新连接之前拒绝此类写入（SQLSTATE `DCAP2`）。任何受支持的配置都不会设置该默认值，因此正常升级不会有任何变化。如果您设置过：请将其移除，然后重启 device-management 和 user-management，或最多等待一小时，让它们的连接池替换旧连接。如果这些服务通过 PgBouncer 等连接池程序访问 PostgreSQL，重启服务并不会替换连接池程序自身与服务器之间的连接：也请回收这些连接（PgBouncer 可使用 `RECONNECT <database>`）。在此之前，这些旧连接上的设备共享属性写入会以 `DCAP2` 失败，而不是绕过防护。就绪查询和启动批量变更现在也要求新防护存在。
- **升级会在属性表上创建两个索引。每次创建期间，属性写入都会等待。** 第一个完成更新的 device-management Pod 会先为孤立属性检查创建软删除索引，再为属性等值查询创建值摘要索引，并刷新该表的统计信息。创建期间读取可以继续。在内存中的 870 万条属性表上，软删除索引耗时不到两秒。请为摘要索引以及从冷存储读取预留额外时间。原始值索引在 v1.11 中仍然保留，因此其现有的大值限制依然适用。
- **`full` 配置文件现在会部署自动化区域（预览）。** 它是意图层的所在。其资源和操作见“声明式意图”说明。除此之外，它还为持有 `intent:read` 的调用方提供 `automationInfo`（意图所受的限制、编译器构建版本，以及意图不能对设备执行操作）。内置角色的初始权限列表均未单独列出 `intent:read`，但租户管理员角色的通配符权限包含它；其他角色需要被授予该权限。它不持有消息代理登录凭据；它与消息代理的唯一接触是一次匿名检查，见“消息代理边界”说明。`default`、`telemetry` 和 `ingest-only` 配置文件不会部署它；`dcctl enable-area <provider> <instance> automation` 可将其添加到任何实例。
  - **`full` 实例在升级时会获得该区域**，并因此在共享关系存储上多占用一个连接池。升级会在更改任何内容之前检查这一需求：如果存储没有空间容纳额外的连接，`full` 实例的 `dcctl upgrade` 会被拒绝，拒绝信息会在所需连接中列出该区域，并且不会更改任何内容。对于由 `dcctl` 管理的实例，请用更大的 `--max-connections` 重新运行其最初的 `dcctl install` 命令，以提高集群的数据库连接预算，然后重试 `dcctl upgrade`。对于仅使用 chart 的实例，也可以清除 `profile`，提供一份不含 `automation` 的显式 `enabledFunctionalAreas` 列表，然后运行 `helm upgrade`。
  - **它的 Pod 使用自己的凭据获取服务令牌**，凭据位于 Secret `dci-<id>-mint-automation`（键 `credential`，至少 32 个字符）中。`dcctl` 会写入该 Secret。自行管理 Secret 的安装必须创建它，或在 `instance.areaMintSecrets` 中指定另一个，或在 `enabledFunctionalAreas` 中不包含 `automation`；否则自动化 Pod 无法启动，`helm upgrade --wait` 会超时。user-management 的 Deployment 会为挂载它而滚动一次。
  - 在无法通过 user-management 确认租户处于活动状态时，该区域会拒绝所有请求。升级期间，在 user-management 完成滚动之前，它会返回 `DEPENDENCY_UNAVAILABLE`。
  - 该区域不持有消息代理登录凭据，因此在消息代理不对客户端进行身份验证的实例上会被拒绝；该拒绝的说明见精简配置那条说明。
- **自动化区域使用自己的登录名登录关系存储，其模式由一个迁移 Job 应用。** 它的 Pod 以 `<id>_automation` 身份登录，该登录名不拥有任何对象，只能读写该区域使用的行；它们从不使用实例的数据库登录名，也不会执行任何模式变更。它们在启动时检查数据库权限，如果该登录名的权限超出上述范围，就拒绝提供服务。模式由 `<id>-automation-migrate` 应用，这是一个安装前和升级前的钩子 Job，它以实例的登录名登录，并只授予该区域登录名其被允许的权限。未运行该区域的实例不受任何影响。
  - **`dcctl` 会在发布之前创建该登录名及其 Secret `dci-<id>-rdb-automation`**（键 `username` 和 `password`）。没有它，自动化 Pod 无法启动。自行管理 Secret 的安装必须创建该登录名和 Secret，并在 `instance.areaDatabaseSecrets.automation` 中指定该 Secret；每当密码更改时，请将 `instance.areaDatabaseLoginGenerations.automation` 设置为新值，以便该区域的 Pod 使用新密码重新启动。
  - **仅使用 Helm 升级的实例需要在升级之前创建该登录名。** 启用自动化后，在 `instance.areaDatabaseSecrets.automation` 指定该登录名的 Secret 之前，chart 会拒绝渲染；在该登录名不存在时，迁移 Job 也会拒绝运行。使用 `dcctl upgrade` 升级会创建两者并设置该值。不使用 dcctl 时，请先创建登录名 `<id>_automation`（它只能登录，其权限由该 Job 授予），并在实例命名空间中创建一个包含其 `username` 和 `password` 的 Secret，设置该值后再升级；或在 `enabledFunctionalAreas` 中不包含 `automation`。
  - **升级会等待该 Job。** 如果它失败，发布即失败，不会滚动任何内容，`dcctl` 会打印该 Job 的日志。请修复其中指出的问题，然后重新运行升级：该 Job 只会重新应用尚未应用的内容。其时间限制和重试次数分别为 `areaMigration.activeDeadlineSeconds` 和 `areaMigration.backoffLimit`。
  - **该区域的连接池由它自己的登录名持有**，而不是实例的登录名；实例的登录名则需要为该 Job 多预留两个连接。升级的预算检查会同时计算这两个登录名，如果存储没有足够空间，升级会在更改任何内容之前被拒绝。
- **自动化区域的 Pod 拒绝使用完整的实例配置启动。** 自动化 Pod 只加载 `dci-<id>-config-automation` 中的精简文档，并且只使用该区域自己的数据库登录凭据。如果该 Secret 包含完整的实例文档，或精简集合之外的任何键（共享凭据、数据库密码、消息代理登录凭据），Pod 会在启动时退出，并指出被拒绝的键，但绝不显示其值。它不会回退到实例配置，也不会回退到实例的数据库登录凭据。由 `dcctl` 管理的安装会写入正确的文档；自行管理配置 Secret（`instance.existingSecret`）的安装必须在其中放入精简文档，而不是 `dci-<id>-config` 的副本。
- **自动化区域挂载实例配置的精简副本，其中不含任何共享凭据。** 其他所有区域仍然挂载 `dci-<id>-config`。自动化区域改为在同一路径挂载 `dci-<id>-config-automation`：即将实例文档精简为该区域所需的端点和设置，不含服务认证密钥、密钥存储根密钥、数据库密码或消息代理登录凭据。`dcctl` 会写入它，并写入第二个 Secret `dci-<id>-config-automation-migrate`：即精简为数据库配置的实例文档，由该区域的迁移 Job 代替实例文档挂载。自动化 Pod 从不挂载后者，迁移 Job 也会拒绝在完整的实例文档上启动。其他区域的 Pod 不受影响。
  - **不持有消息代理登录凭据的区域需要一个会进行身份验证的消息代理。** 如果实例的消息代理未启用身份验证，`dcctl` 会拒绝部署自动化区域；使用内联配置时，chart 也会拒绝。OpenTofu 的 `instance` 根模块新增变量 `area_bound_areas_enabled`，其前置条件要求在该变量列出区域时 `nats_enable_auth` 为 true。`dcctl` 会传入该变量；手动应用的根模块只有在您设置该变量时才会执行此检查。
  - **自行管理配置 Secret 的安装**（`instance.existingSecret`）如果启用自动化区域，还必须创建 `dci-<id>-config-automation`（精简文档位于键 `instance` 下），并将 `instance.areaConfigChecksums.automation` 设置为其 SHA-256；否则渲染会失败并指出该值。升级前还必须创建 `dci-<id>-config-automation-migrate`（精简为 `persistence.rdb` 的实例文档，位于键 `instance` 下）：并将 `instance.areaMigrateConfigChecksums.automation` 设置为其 SHA-256：迁移 Job 会挂载它，缺少该值时 chart 会拒绝渲染并指出该 Secret。如果该 Secret 不存在或没有 `instance` 键，迁移 Job 会立即失败，并给出指出该 Secret 的消息。
  - 启用 `networkPolicy.enabled` 时，自动化区域会获得自己的出站策略：集群 DNS、user-management、device-management 和关系存储，除此之外没有其他目标（不含消息代理）。该策略不再要求启用 outbound-connectors，而是要求启用 outbound-connectors 或自动化区域之一。
  - 对于自动化区域，chart 会拒绝带有 `valueFrom` 的 `functionalAreas.automation.extraEnv` 条目，并拒绝在 `blobStorage.mountAreas` 中包含 `automation`，因此两者都无法将共享凭据带回其 Pod。
  - 在所有区域中，chart 都会拒绝名称以 `DC_RDB_` 开头的 `functionalAreas.<area>.extraEnv` 条目。这些变量承载区域自己的数据库登录凭据，由 chart 从该区域的 Secret 投射；同名条目会将其替换。
- **内部服务调用和用户登录客户端不再携带凭据跟随重定向。** 一个功能区对另一个功能区的调用（携带服务令牌）以及获取该令牌的调用，现在会把重定向报告为调用失败，而不会跟随。`dcctl` 和模拟器使用的用户登录客户端仍会跟随停留在同一主机名上的重定向（例如从 `http` 到 `https`），但会拒绝指向其他主机的重定向，而不会把登录信息或访问令牌发送到那里。集群内没有任何端点会重定向这些调用，因此无需改动；除非你提供给 `dcctl` 的实例地址返回指向其他主机的重定向，此时请直接使用最终地址。
- **使用操作员配色的仪表板以更新的定义格式保存。** 配色为**操作员**的仪表板以 `schemaVersion` 4 存储；其他仪表板仍为 3。早于本版本的软件会以“由更新版本保存”为由拒绝打开版本 4 的仪表板：升级前加载且此后未重新加载的控制台标签页或 `/dash` 页面，以及嵌入了较早版本 `@devicechain/dashboards` 的应用。这是有意为之，否则较早的编辑器会打开该仪表板、丢弃配色并把这一丢失保存下来。升级后请重新加载控制台和 `/dash` 标签页；对于嵌入仪表板的应用，请先更新其仪表板软件包，再把它显示的仪表板设为**操作员**。把配色改回**标准**后，仪表板会再次以版本 3 存储。`?palette=operator` 参数和 `palette` 属性不会改变任何已存储的内容。
- **从 `v1.10.0` 升级时：每条规则最近一次恢复的记录现在可以在升级过程中保留下来。** 支持从任何 `v1.10.x` 升级。自 `v1.10.1` 起，event-processing 会把每条规则最近一次恢复的时间写入检测检查点，并且永不过期地保留；`v1.10.0` 的 Pod 不保留这项记录，如果它在滚动升级期间从已升级的 Pod 手中重新取得主导权，它写入的检查点就不含这项记录。在本版本之前，这会使凡是早于约十分钟事件时间的恢复都丢失记录，此后一条时间戳早于这类恢复的迟到读数可能被当作新的越限：规则认为自己处于触发状态，而其告警仍为已恢复，并且在条件先恢复、再次满足之前忽略之后的越限。自本版本起，event-processing 还会把这项记录另存一份在检查点旁边、`v1.10.0` 的 Pod 不会写入的位置，重启时对每台设备取两者中较晚的一个。因此，已升级的 Pod 写入过的记录不会再因为 `v1.10.0` 的 Pod 重新取得主导权而丢失；如果该 Pod 让某条规则在记录中已有的恢复之上保持触发状态，已升级的 Pod 下一次取得主导权时会予以纠正。本次升级会在检测检查点表中增加一个可为空的列；升级前后无需任何操作。有两种情况没有变化，因为它们从未有过记录：升级开始之前在 `v1.10.0` 下发生的恢复，以及 `v1.10.0` 的 Pod 在滚动期间主导时自己发出的恢复（它只记住约十分钟事件时间）。如果升级后某台设备持续越限而其告警并未触发，请发布其设备配置文件的新版本：新版本的规则不继承任何状态，下一次越限会触发告警。已经运行 `v1.10.1` 的实例不受影响。完整说明见[升级到 v1.10.1 前](/1.12/deployment/releases-and-upgrades#v1101-before-upgrade)。
- **单个设备不再能耗尽其租户的全部接入限额。** 在平台的 MQTT 和 NATS 代理上，每个设备现在被限制在其租户限额的一个份额内（默认为一半），因此一个发送速度远超其他设备的设备不再导致该租户其他设备的流量被削减。超出设备份额的流量会被丢弃，并计入 `total_msg_device_share_limited`。普通设备组成的设备群不受影响。流量主要来自一两个设备的租户，可能会更早被削减。如需保留以前的行为，请在 `event-sources` 配置中设置 `ingestRateLimit.deviceShare: 1`。请仅在所有 `event-sources` pod 都运行此版本后再设置该键，因为早期版本无法识别它并会拒绝启动。参见[单个设备在限额中的份额](../concepts/governance.md#device-share)。
- **租户会话的 API 客户端不再跟随离开 TLS 的重定向。** 用户登录会话为调用租户 GraphQL 端点而提供的 HTTP 客户端，不再跟随从 `https` 地址到同一主机上 `http` 地址的重定向，因此其访问令牌不会被发送到该 `http` 地址；调用会失败并指出该重定向。从 `http` 到 `https` 的重定向仍会被跟随。此变更适用于 `dcctl` 和模拟器使用的客户端，服务器端没有任何变化。如果你提供给它们的端点返回这样的重定向，请直接使用最终的 `https` 地址。
- **用户登录客户端不再跟随离开 TLS 的重定向。** 发送到 `https` 地址的登录或令牌刷新请求，在服务器返回重定向时，不再被重新发送到同一主机上的 `http` 地址；调用会失败并指出该重定向。从 `http` 到 `https` 的重定向仍会被跟随。此变更适用于 `dcctl` 和模拟器使用的登录客户端，服务器端没有任何变化。如果你提供给 `dcctl` 的实例地址返回这样的重定向，请直接使用最终的 `https` 地址。
- **`mcp`、`sparkplug-ingest` 和 `lwm2m-ingest` 拒绝会额外创建 Pod 的滚动发布。** 这些区域只能运行一个提供服务的 Pod，且均默认使用 `strategy: Recreate`。以前，将其中之一改为 `strategy: RollingUpdate`，同时全局的 `rollingUpdate.maxSurge` 大于 0（默认为 1）时，chart 仍会渲染，于是每次发布都会先启动新 Pod 再停止旧 Pod，两个 Pod 同时提供服务：对 `mcp` 而言，客户端会在中途因 "session not found" 而失败。chart 现在会拒绝这种组合，并给出该区域自身的原因。如果您为这三个区域中的任何一个设置了 `functionalAreas.<area>.strategy: RollingUpdate`，请在升级前移除该覆盖（恢复为 `Recreate`），或设置 `rollingUpdate.maxSurge: 0` 和 `rollingUpdate.maxUnavailable: 1`；请注意这两个设置适用于所有区域。保留默认策略的安装不受影响。
- **租户打开的 GraphQL 订阅现在跨连接设有上限。**此前唯一的上限是一个 WebSocket 连接上 1,000 个订阅，因此客户端再开一个连接就又得到 1,000 个。现在一个租户同时最多打开 20,000 个订阅，统计范围包括该租户的所有连接、提供订阅的三个服务（device-management、event-management 和 event-processing）以及每个服务的所有副本。控制台、仪表板查看器和各 SDK 远达不到这个数字：它们打开的最大规模是一个 500 台设备的仪表板页面上每台设备一个订阅。如果你运行自己的客户端，并为一个租户保持超过 20,000 个打开的订阅，升级后超出上限的订阅会被拒绝，返回带有 `extensions.code` `LIMIT_EXCEEDED` 和文本 `subscriptions per tenant` 的 `error` 消息；连接及其上的其他订阅不受影响。要为实例调高或调低该数字，请先等所有 pod 都升级到 v1.11 或更高版本，因为上一版本的 pod 无法在包含该键的实例配置上启动；chart 默认不渲染该键。之后，仅使用 chart 的安装可以在 Helm values 中设置 `instance.config.infrastructure.graphql.maxSubscriptionsPerTenant`，或在其外部管理的实例配置文档中设置 `infrastructure.graphql.maxSubscriptionsPerTenant`。`dcctl --values` 会拒绝该键。缺失、为零或为负的值表示 20,000，没有任何值可以关闭该上限。计数保存在新的键值 bucket `dc_subscription_occupancy` 中，升级会在新 pod 启动之前创建它，它预留 16 MiB 的 JetStream 存储。未关闭订阅就停止运行的 pod 会在约 35 秒内停止对这些订阅计数。如果无法访问该 bucket，订阅仍会被接受，每个副本把租户上限应用于它自己持有的订阅；`devicechain_graphql_subscription_admissions_total{result="admitted_unshared"}` 统计这类接受，`result="refused"` 统计拒绝。参见[通过 WebSocket 订阅](../reference/graphql-api.md#subscriptions-over-websocket)。

#### v1.11.0 新增内容 {#v1110-whats-new}

- **测量值的分析视图现在公开 `text_value`。** `analytics.measurement_events` 新增 `text_value` 列，保存 `STRING` 读数的值；数值读数的该列为 `NULL`，其值仍在 `value` 中。这取代了此前“该视图不提供文本列”的说明。该列在第一个已更新的 Pod 启动时添加；滚动升级期间，仍运行上一版本的 Pod 不会改动这个更宽的视图，因此显式列出列名的 BI 查询继续有效。
- **在滚动升级期间，自动化区域会自行恢复其服务令牌。** 以前，当该区域向上一版本的 user-management pod 请求服务令牌并被拒绝时，每次重试都会复用同一个连接，因此只要该 pod 仍在运行，它就可能一直连到这个 pod 并一直被拒绝，即使旁边已有升级后的 pod 在提供服务。现在每次令牌请求都会使用独立的连接，因此一旦有升级后的 pod 提供服务，重试即可连到它。
- **减少定期设备清理的扫描开销。** 清理孤立设备属性时，现在使用租户索引分别从未删除和已删除的行中选择候选项。没有孤立属性的租户在每轮清理中不再扫描其他租户的属性。
- 属性相等查询使用摘要索引，并对原始值进行精确比较。旧的原始值索引会拒绝超过约 2.7 KB 的不可压缩值；本次发布保留该索引以支持滚动升级。后续次要版本将移除旧索引，届时将解除这一限制。
- **自动化区域会自行检查消息代理是否拒绝匿名客户端。** 该区域不持有消息代理登录凭据，因此它的安全性依赖于消息代理对每个客户端进行身份验证。它在启动时以及之后每 60 秒向消息代理打开一个不提供任何凭据的连接，并在消息代理作出答复后立即关闭。
  - **如果消息代理接受了该连接，该区域将不会启动**，并在日志中提示启用消息代理的身份验证。
  - **如果消息代理之后开始接受该连接**，自动化 Pod 会退出其 Service 端点（`/readyz` 返回 503），并且除 `suspendIntent` 和 `retireIntent` 之外的所有意图变更都会以新代码 `BOUNDARY_NOT_HELD` 被拒绝。Pod 不会被重启。当之后的某次检查再次被拒绝时，这两种状态都会解除。当检查无法作出判断（例如 TLS 不匹配）或三分钟内没有任何检查完成时，也会出现同样的情况。
  - 在消息代理作出答复之前就被网络拒绝的连接（出站策略即是如此）视为被拒绝。
  - 每次检查都会计入 `devicechain_automation_broker_probe_total`，并带有 `result` 标签（`open`、`refused`、`unreachable` 或 `inconclusive`）。`result="open"` 的任何增长都表示消息代理接纳了一个未提供任何凭据的客户端。
- **自动化计数（Preview）。** GraphQL 搜索总数的描述现在明确以期望记录为依据：即 DeviceChain 保存的配置，而非设备上报的数据。
- **`dcctl bootstrap --ui=tui` 显示 URL 类参数时会遮盖其中的凭据。** 审阅界面中的等效命令，以及退出终端界面时打印的命令，在显示 `--registry`、`--restore-tsdb-from` 和 `--object-store-s3-endpoint` 时，会遮盖 URL 中的用户名、密码、查询参数或片段，与 `dcctl install` 显示其 URL 类参数的方式一致。不含凭据的 URL 按原样显示，而 bootstrap 本身仍使用您输入的原始值运行。
- **代理（broker）与 operator 镜像的依赖更新。** 代理镜像现在使用与平台其余部分相同修订版的 `github.com/gorilla/websocket` 构建，operator 则使用 `github.com/google/cel-go` v0.30.0；两者都包含针对已公布安全公告的修复。两项更新均不改变行为或配置。
- **`bulk_change_reconciler_lag_measurable`。** device-management 新增的仪表：Pod 能够测量批量变更协调器延迟时为 1，租户分片启用时（此时不进行该测量）为 0。所有 Pod 都读数为 0 时，`BulkChangesSettlementLagging` 只关注结算期限，而不会在分片启用期间一直触发。仅当延迟序列对应的可测量指标明确为 0 时才抑制该序列；滚动升级期间，没有新指标的旧 Pod 仍保留协调器告警覆盖。未启用分片的实例没有任何变化。
- **控制保持会记录命令证据（预览）。** 命令投递会记录 device-management 的 `controlAdmission` 对单条命令、批次及其重试、活动周期以及已批准的智能体提案中的命令本应给出的结论。证据包括 `ADMITTED`、`MANUAL_OVER_HOLD` 或后续版本将给出的拒绝代码（`CONTROL_HOLD`、`CONTROL_CLAIM`），以及评估命令时所依据的声明代数。参见[控制保持](../guides/control-holds.md#command-evidence)。
  - **没有任何功能依据它采取行动。** 记录的回答为拒绝代码的命令，其入队、下发和送达与其他命令完全相同。在此版本中，任何保持都不会阻止、延迟或取消命令。
  - 当问题无法得到回答时，命令照常创建且不保存任何内容。这包括滚动升级期间旧版本的 device-management 服务器，它不提供该查询。未得到回答的问题绝不会被记录为已准入。读取每次询问最多等待一秒，整个批次最多五秒。
  - 该记录目前还不是 GraphQL API 的字段。`control_evidence_devices_total{path,outcome}` 按路径（`single`、`batch`、`retry`、`campaign`、`proposal`）和结果（`recorded`、`unavailable`、`not_found`、`shortcircuit`）统计被询问的设备数。
  - 如果回答显示租户从未持有过声明（代数为 `0`），每台命令投递服务器会在两秒内不经询问，直接为该租户已验证的设备记录 `ADMITTED` 和代数 `0`（`shortcircuit`）。因此，租户首个声明可能不会体现在其后两秒内创建的命令记录中。该时间段的记录计数是近似值。
  - 对于有有效保持的租户，通常每条单独的命令发送一次证据请求，批次中每组最多 500 台不同的设备发送一次请求。在入队基准测试中，每次请求增加了几毫秒的延迟。对于从未持有过声明的租户，测试允许单条命令的 p99 延迟最多增加 1 毫秒，批次的 p50 延迟最多增加 5%。批次的 p99 和有有效保持的租户的单独测试结果仅供参考。
  - 升级前创建的命令，或在升级滚动期间由旧版本的命令投递服务器创建的命令，不保存任何内容。
- **命令和命令批次会记录其到达方式（预览）。** `Command` 和 `CommandBatch` 新增 `originClass`
  字段，说明平台如何对其到达方式进行分类：`MANUAL` 表示某人使用自己的登录身份操作，`SCHEDULE`
  表示规则对检测结果作出响应或活动按计划触发，`OPTIMIZATION` 表示智能体、已批准的智能体提案、服务
  账户，或任何无法证明属于上述类别的来源。该值由平台验证过的令牌推导得出，任何调用方都无法设置。
  它仅作记录：本版本中没有任何功能依据它采取行动。升级前创建的命令和批次，或在升级滚动期间由上一
  版本的服务器创建的命令和批次，显示为 `null`。该字段为预览功能，可能在次要版本中发生变化。
- **控制台中的 API 浏览器。** **连接 → API 浏览器**以你自己的登录身份对某个区域运行 GraphQL 查询或变更，运维区域则使用运维人员的登录。建议和检查来自每个控制台版本自带的已发布模式，因此在关闭自省的情况下也能使用：它从不向服务器请求模式，对于所选区域不是单个有效查询或变更的文档不会被发送。请参阅 [API 浏览器](../user-guide/api-explorer.md)一章。
- **`@devicechain/client` 可访问 event-management 管理 API。** `AREAS` 和 `Area` 类型现在包含 `event-management/admin`，因此 `gql('event-management/admin', …)` 会使用身份令牌调用它。
- **控制台中可搜索的事件历史。** 设备的 **Events** 选项卡现在可以翻页浏览设备的全部已存储历史，而不再只显示最近 10 条事件，并可按时间范围（预设或自定义）、事件类型，以及事件所记录的资产、区域、客户或组进行筛选。**Monitor → Event history** 在成员可读取的所有设备中提供相同的搜索，并可按设备筛选。各页读取时不统计全部匹配数，因此较长的历史依然快速。仅限部分客户的成员只能看到其客户的事件，与设备页面一致。
- **控制台与仪表板查看器新增德语（预览）。** 德语目前是预览版翻译，尚待母语人士审校，措辞可能会有所调整。控制台和 `/dash` 查看器的语言切换器现在提供 Deutsch，租户默认语言设置也接受 `de`。控制台的每个界面均已翻译（使用敬称 “Sie”）；共享的仪表板小部件在其自身的德语文案到位之前仍显示英文。未选择德语的用户不受任何影响。
- **控制保持：现在会统计保持本应拒绝的操作。** 在对设备期望配置的变更提交之后（设置或移除共享属性、恢复或复制配置、导入分面值、批量变更的一行），device-management 会计算控制准入本应给出的结论并进行计数。这不会拒绝、延迟或更改任何操作：变更在被评估之前已经提交并返回。
  - `dc_control_admission_total{path,class,outcome}` 按路径（`set`、`unset`、`restore`、`copy`、`import`、`fleet`）、来源类别和结果（`admitted`、`manual_over_hold`、`would_refuse`、`unavailable`）统计变更。`dc_control_admission_dropped_total{reason}` 统计因有界队列或缓冲区已满而放弃的观察。
  - 对于曾经持有过声明的租户，同样的计数会按保持、按小时保存，每 30 秒写入一次。这些计数是近似值：如果 Pod 突然停止，尚未写入的计数会丢失；在结果不明确的失败之后重试的写入可能被累加两次；在滚动升级期间，旧版本的 Pod 不做任何计数。
  - `unavailable` 表示无法得出结论，例如被保持的组版本的已解析成员关系缺失时。它绝不表示已准入。
- **控制保持：询问准入会给出什么结论（预览）。** device-management 提供了一个新的只读查询 `controlAdmission`，它回答控制准入对最多 500 台设备中每台设备上的一个效果（某个来源类别、直接或批量、作用于某个属性键或命令键）会给出什么结论。它需要 `device:read`。参见[控制保持](../guides/control-holds.md#admission)。
  - **它只是证据：此版本不拒绝任何操作。** 任何回答都不会阻止、延迟或改道任何操作，`enforced` 始终为 `false`，不得把 `WOULD_REFUSE` 当作拒绝。该查询不获取任何锁，也不更改任何内容。
  - 每个条目要么返回 `EVALUATED` 及原始的 `outcome`（`ADMITTED`、`MANUAL_OVER_HOLD`、`WOULD_REFUSE`），要么返回 `DEVICE_NOT_FOUND`、`UNRESOLVED_SCOPE` 或 `UNAVAILABLE`，后三者不构成任何方向的证据。`claimGeneration` 是十进制字符串；对于没有 `control:hold` 的访问受限成员，它为 null。当证据完全无法读取时，请求会以错误代码 `CONTROL_ADMISSION_UNAVAILABLE` 失败，且不返回数据。
  - 平台服务可以描述任意效果。其他所有调用方都按自身评估：指定其他写入方，或高于自身的来源类别，会以 `INVALID_VALUE` 被拒绝。
  - 起决定作用的声明的令牌只会告知能够读取该声明的调用方：没有 `control:hold` 时不会告知；对于访问受限的成员，范围之外的声明也不会告知。对于其访问范围之外的设备，这类成员得到的回答是 `DEVICE_NOT_FOUND`，与不存在的设备完全相同；没有 `control:hold` 时，其回答只基于其访问范围内的声明。
  - `ControlClaim` 新增 `scopeState`（`RESOLVED` 或 `UNRESOLVED`）：声明的范围此刻能否解析为设备。对于访问受限的成员，已不在其访问范围内的设备或组返回 `UNRESOLVED`。
- **控制保持（预览）。** device-management 现在提供控制保持：某个人对一台设备、或对动态设备组某个已发布版本的控制点位所做的有记录的声明，必须填写原因，到期时间最长七天。变更 `placeControlHold`、`renewControlHold` 和 `releaseControlHold` 以及查询 `controlClaim` 和 `controlClaims` 都需要新的 `control:hold` 权限。参见[控制保持](../guides/control-holds.md)。
  - **在此版本中，保持只做记录，不拒绝任何操作。** 不会有任何属性写入、命令、批量变更或计划因为存在保持而被阻止、延迟或取消；每条声明都返回 `enforced: false`，没有任何设置可以开启强制执行。不要依赖保持来保护设备。
  - 只有直接登录的人员可以放置、续期或释放保持；代理、服务账号和服务会被拒绝。被限制在某个客户或组的成员只能操作该范围内的保持。任何拥有 `control:hold` 且能看到某个保持的人都可以释放它，无论放置者是谁。
  - `control:hold` 不属于任何内置角色；`*` 满足它。请在所有 user-management Pod 都运行 v1.11 之后再把它授予自定义角色，并在回退到更早版本之前移除这些授权：旧版本的 Pod 会拒绝对包含其未知权限的角色的任何编辑。
  - 到期时间已过的保持会由每分钟运行一次的处理过程标记为 `EXPIRED`（`devicechain_devicemanagement_control_claim_sweep_passes_total`）。保持在到期时即已不再有效；该标记只是把这一点记录下来。在滚动升级期间，如果旧版本的 Pod 移除了某个被保持的组版本的已解析成员关系，同一处理过程会将其恢复。`device_control_claims_swept_total{result}` 统计它标记的（`expired`）和恢复的（`membership_restored`）数量。
- **仪表板的操作员配色。** 仪表板现在可以使用遵循 ISA-101 原则的高性能操作员主题绘制：处于正常状态的一切都是灰色，颜色只留给告警严重级别（每个级别各有自己的色相），标签清晰可读，键盘焦点带有醒目的粗轮廓，并一致地应用于文字、卡片和图表。可在仪表板编辑器中选择（**配色**：**操作员**），或通过 `/dash/?palette=operator` 只对一次查看生效；嵌入应用可向 `DashboardRenderer` 传入 `palette="operator"`。该配色仅作用于仪表板本身，周围页面保留自己的颜色，并跟随页面的浅色或深色主题。它是一种遵循这些原则的设计辅助，而不是符合该标准的认证。
- **数据库连接池现已可见。** 每个带关系型数据库的服务现在都会导出其连接池自身的统计信息，在每次抓取时读取：打开、使用中、空闲和最大连接数，以及调用方等待连接的次数和时长计数器。`pool` 标签区分服务自己的数据库与分片或访客连接。若在使用中的连接处于最大值时 `db_pool_wait_duration_seconds_total` 的速率上升，说明连接池对当前工作而言太小。参见[数据库连接池](./metrics-reference.md#database-pools)。
- **`dcctl` 会恢复被禁用的实例数据库登录的登录能力。** 当 `dcctl bootstrap` 在某个实例上重新运行，或 `dcctl upgrade` 收敛某个功能区自己的数据库登录时，如果该登录在 `dcctl` 之外被改为 `NOLOGIN`，现在也会重新启用其登录能力（`LOGIN`）。此前，运行会设置密码和连接上限并报告成功，却让服务拿到一个无法登录的账号。无需任何改动；从未被修改过的登录不受影响。
- **`dcctl disable-area` 从运行中的实例移除一个领域，并保留其数据。** 在此版本中，它适用于绑定了专属数据库登录和专属签发凭据的领域，即 `automation`（预览功能）；其他任何领域仍会被拒绝，原因是将领域从部署中移除会使其数据无服务可用。它等同于 `dcctl upgrade`：从实例已记录的领域中去掉该领域，并使用实例当前运行的版本，因此之后的常规升级不会把它带回来。领域离开 release 之后，命令会移除 release 从未拥有的内容：该领域失败的迁移 Job 和 Pod、它的数据库登录，以及 `dcctl` 为其写入的四个 Secret。只有在登录不拥有任何对象时才会将其删除；如果它拥有任何对象，命令会列出这些对象、不删除任何内容并以错误退出。否则，命令会逐一撤销该登录在实例数据库中被授予的每项权限，然后将其删除；命令执行的任何操作都无法删除数据表。只有此实例的 `dcctl` 写入的 Secret 才会被删除。该领域的 schema 和数据行不会被触碰，租户清除仍会清除它们，`dcctl enable-area` 会在同一份数据上用新的登录和新的凭据把该领域带回来。`--dry-run` 会说明将移除什么；被中断或中途被拒绝的运行，再次运行该命令即可完成；对已经关闭的领域运行该命令不会改变任何内容（命令会先检查集群确实不再运行该领域）。数据库恢复之后，`dcctl upgrade` 会重新创建该领域的登录和 Secret。`dcctl enable-area --help` 的文字不再说没有停用领域的命令。
- **`dcctl upgrade` 在重新启用已禁用的功能区数据库登录之前会重新对其进行准入。** 功能区自己的数据库登录若在 `dcctl` 之外被改为 `NOLOGIN`，只按其仍然打开的会话计入关系存储的连接预算，因为 `NOLOGIN` 阻止新连接但不会结束任何现有连接；这些会话关闭后，其连接可能被分配给其他实例。准入其他实例时会计入这些仍打开的会话，而不会在其 Pod 的连接池仍在使用时把已禁用的登录视为不占用任何连接。重新启用它的升级现在会先检查预算；存储没有余量时，会在任何改动发生之前拒绝，而不会让该登录超出预算地恢复。另外，`dcctl` 拒绝的登录（例如被授予了 `dcctl` 从不授予的角色成员关系的登录）现在会在被改动之前就被拒绝：它保留原密码并保持禁用，而不会在拒绝之前被重新启用并设置为其 Secret 中的密码。

命令要求有证据确认所选实例存在；实例不存在或无法确认其存在时会报错。检查会忽略正在终止和已完成的 Pod，但仍要求至少一个 Ready 的服务 Pod。Secret 引用检查涵盖 init 和临时容器，并遵循 Deployment 中的数据库 Secret 引用，包括自定义名称。`config-wiring` 和 `runtime-load` 除 Pod 模板外还会读取所有仍在运行的 Pod（包括正在终止的 Pod），因此在滚动升级期间，只有上一版本的 Pod 全部消失后这两项检查才会通过。

- **`dcctl doctor`（预览）检查实例上自动化区域的边界。** `dcctl doctor --instance ID` 读取集群，并逐项报告：该区域是否以自己专属的登录名登录数据库（`db-secret`）、其迁移 Job 是否已完成（`migration`）、其服务 Pod 是否 Ready 并使用该登录名（`serving-pods`）、它们是否挂载该区域精简后的配置文档而不是实例文档（`config-wiring`）、该文档是否通过该区域的允许列表并与 Pod 模板的摘要一致（`config-document`），以及消息代理是否拒绝不提供任何凭据的客户端（`broker-anonymous`）。它不会打开数据库连接，也不会出示任何凭据。
  - 每项检查的结果为 `pass`、`fail` 或 `unknown`。`privileges` 始终为 `unknown`，详情为“privileges not re-verified since pod start”：Ready 的 Pod、已完成的迁移 Job 以及服务在启动时取得的授权报告，描述的都是 Pod 启动那一刻的情况；而要查看当前的授权就必须登录数据库，该命令从不这样做。成功的迁移 Job 在完成后会被删除，因此找不到该 Job 时报告为 `not-retained`，绝不算作失败。
  - `runtime-load` 报告当前运行的每个 Pod 是否都通过该区域的精简加载器读取配置。只有每个 Pod 都同时表明以下各点时才会通过：其容器运行的镜像按摘要（digest）就是构建此 `dcctl` 的那个版本所发布的自动化镜像（`dcctl version` 在 `automation` 一行输出该摘要）；容器以镜像自带的入口点、以该区域的身份启动，且运行其二进制文件的目录上没有挂载任何卷；它在配置路径上的挂载就是该区域的完整文档，且其上没有再挂载任何内容；该文档通过允许列表，带有该 Pod 自身被标记的摘要，并且自 Pod 启动以来没有被写入过。其他任何情况都是 `unknown`，既不是 `fail` 也不是 `pass`：两个版本的 Pod 并存、其他版本的 Pod、被替换的镜像、其他镜像仓库、本地构建的镜像、尚未启动的 Pod，或无法读取的证据。请使用与实例所运行版本相同的 `dcctl`。通过只说明加载器以及与之连接的文档，并不是进程实际读取字节的记录。
  - 所有检查都通过时退出状态为 0，任一检查失败时为 1，没有失败但有 `unknown` 时为 2。由于 `privileges` 始终为 `unknown`，健康的实例会以 2 退出，并列出这些未知项。已确认存在但未声明该区域的实例只输出一行并以 0 退出。`--json` 将报告作为 stdout 上唯一的输出。
  - `--expect-fail CHECK` 是反向对照：只有当运行以 1 退出、该检查就是失败的那一项、且其他所有检查都保持健康状态时，才以 0 退出。例如，在向匿名客户端开放消息代理之后运行 `dcctl doctor --instance default --expect-fail broker-anonymous`。退出状态 2 永远不能满足它。
- **安装程序的集群检查不再累积 kubeconfig 加载。** 如果读取 kubeconfig 或其引用的文件发生停滞（例如网络共享不可用），每次点击 Recheck 都会再启动一次卡住的读取。现在同一时间只运行一次加载：上一次仍在运行时，集群检查会立即报告 UNKNOWN，并显示 "a previous kubeconfig load is still running"，待其返回后的第一次 Recheck 会重新加载。
- **`dcctl upgrade` 在检查预算后重新启用已禁用的实例数据库登录。** 如果实例自己的数据库登录在 `dcctl` 之外被改为 `NOLOGIN`，以前不改变其连接上限的升级会让它保持禁用并继续发布：Pod 已有的连接池连接仍然可用，但所有新连接（首先是新 Pod 的连接）都会被拒绝。现在升级会把已禁用的登录当作即将创建的登录来处理。在做任何改动之前，它会检查关系存储是否有余量容纳该登录的连接；没有余量时会拒绝，并在消息中指出该登录已被禁用。有余量时，它会在发布之前重新启用登录（`LOGIN`），并保留该登录的密码。从未被改动过的登录不受影响。
- **`dcctl destroy` 不再等待 PostgreSQL 的 autovacuum 离开实例的数据库。** 以前，如果恰好有 autovacuum 工作进程正在处理实例的数据库，删除该数据库会被拒绝并报 "permission denied to terminate process"，destroy 会一直重试到 vacuum 结束；对于大型数据库，这可能耗尽 destroy 的等待时间。现在 destroy 会在删除过程中结束该工作进程并继续执行。对于无法结束的会话（例如超级用户的会话），仍会像以前一样等待。
- **规则检测不再因过时的释放记录而跳过交接等待。** 接管规则检测的副本只有在前一个所有者显式释放分区时才会跳过交接等待。此前该检查在写入接管之前读取，因此如果另一个副本在此期间接管了分区、随后与 broker 失联且未释放，就可能被误判为干净释放，新所有者便可能开始读取该副本仍在写入的状态。现在释放检查是接管操作本身的一部分：只有当接管恰好替换了那条释放记录时才算干净，期间发生任何变化都会让新所有者等待。滚动升级期间没有任何变化：运行上一版本的副本读写的是相同的所有权条目。`lease_acquisitions_total` 的 handover 标签遵循同一判定。

- **在交接等待中途停止的规则检测副本，不再替继任者跳过这段等待。** 如果某个副本在不干净的交接后接管了检测、并在等完前一个所有者之前就停止，它不再释放分区，而是让自己的所有权条目自然过期，这样下一个所有者同样会等待，而不会对一个可能仍在写入的所有者得到干净交接的判定。这只影响在不干净交接后 20 秒内被停止的副本；其继任者接管最多会多等一个租约 TTL。`lease_releases_total` 以 `result="withheld"` 计数这类情况。运行上一版本的副本会把过期的条目视为不干净交接，同样会等待。
- **检测引擎现在会报告所保留的最近恢复时间属于哪些租户。** 引擎为每条曾经恢复过的规则与设备组合保留最近一次恢复的时间，且永不过期；此前这些时间只以一个实例总量报告（`devicechain_eventprocessing_detect_fall_floors`），因此告警已全部恢复的租户所持有的状态不会出现在任何逐租户数值中。新的指标 `devicechain_eventprocessing_detect_tenants_over_keyed_state_budget` 统计活动键加上所保留的最近恢复时间后超过逐租户活动键阈值的租户，`event-processing` 的日志会列出每个这样的租户及这两个数值。在有租户越过阈值之前它为零，并且不会低于 `devicechain_eventprocessing_detect_tenants_over_live_key_budget`，后者的含义不变。它仅作报告：不会抑制任何内容，不会丢弃任何保留的时间，也不会更改任何设置、告警规则或已存储的数据。
- **对设备共享属性的写入会记录其来源（Preview）。** 对设备 `SHARED` 属性的每一次写入（设置、取消设置、恢复、复制、分面导入以及舰队操作行）现在都会在属性的代次旁记录其来源：类别（`MANUAL`、`SCHEDULE` 或 `OPTIMIZATION`）、写入者的引用，以及该记录所对应的代次。舰队操作行按其所运行合约版本的批准类型归类。来源仅作记录：此版本中没有任何功能依据它行动，它不会通过 GraphQL 提供，并会随设备和租户一并删除。升级会为属性代次表追加三个可为空的列，不会改写任何现有行。上一版本的服务器所做的写入（包括升级滚动期间）会推进代次，但保持来源为空，因此该值显示为没有记录来源。只有在来源是针对属性当前代次写入时才有效，所以过期的来源绝不会描述更新的值。升级前无需任何操作。
- **dcctl 会对权限过宽的托管口令文件发出警告，并在 Windows 上收紧托管工件的访问权限。** 当 `--escrow-passphrase-file` 指向的文件可被其所有者以外的用户读取时（Linux 和 macOS），`dcctl bootstrap` 和 `dcctl upgrade` 仍会使用它，但会打印一条警告，并给出修复所需的 `chmod 600`。在 Windows 上，`dcctl` 写入的托管工件（包括位于自定义 `--escrow-file` 路径的工件）现在会获得仅授予当前用户访问权限的访问控制列表，而不再继承其所在目录的设置。在网络共享上，该用户是共享服务器指定为文件所有者的帐户，即通常是连接该共享时使用的帐户。如果共享改为把新文件的所有者设为其他帐户，针对该所有者的列表会让你无法访问工件，此时 `dcctl` 会改用其所在目录的访问控制列表，详见关于托管工件在无法应用访问控制列表的任何位置都采用同样回退方式的说明。在不保存逐文件访问控制列表的驱动器上（FAT、exFAT 以及部分网络驱动器），工件仍按原方式写入，并附带一条警告：任何能读取该驱动器的人都能读取它。如果无法在自定义 `--escrow-file` 路径上设置访问控制列表，工件仍会写入，`dcctl` 会警告它沿用所在目录的访问控制列表；在默认路径上，`dcctl bootstrap` 会在写入任何内容之前停止。
- **Windows 上的托管工件在无法应用访问控制列表的任何位置都采用同样的回退方式。** 当自定义 `--escrow-file` 位于在创建文件时拒绝仅限所有者访问控制列表的网络驱动器上，或位于把新文件的所有者设为其他帐户的共享上（例如设置为继承其目录所有者的 Samba 共享，此时仅限所有者的列表会让你无法访问该工件）时，`dcctl` 现在会使用其所在目录的访问控制列表写入工件，并打印一条说明此情况的警告，而不再失败。在默认托管路径上，同样的情况会在保留任何内容之前停止写入，并在消息中指出可以用 `--escrow-file` 写到其他位置。如果访问控制列表只能在文件创建之后设置，`dcctl` 也会发出警告，因为在此期间其他帐户可能已经打开了该文件。工件的临时副本如果因其他程序保持打开而无法删除，现在会在警告中（在默认路径上则在错误中）给出其名称，以便你将其删除。如果看到上述任一警告，请在服务器上限制该目录的访问权限，或将工件移到你的用户配置文件下的目录中。
- **事件搜索游标。** GraphQL 查询 `events` 现在返回可选的 `endCursor`。使用相同筛选条件，将其作为 `after` 传入，即可在延迟事件插入到上一页边界之前时继续翻页，避免重复显示事件。无效游标和来自其他租户的游标会被拒绝。现有的页码和 OFFSET 分页方式保持不变。
- **无法编码为存储形式的事件现在会记录到解码失败流。** 此前，极少数已解码但无法转换为存储形式的事件只会被计数并写入日志，随后被丢弃，事后无从查看。现在，该事件会先记录到其所属租户的解码失败流（保留解码后的事件以便诊断，并对凭据做脱敏），然后才确认其源消息。如果该流不可用，则不会确认消息：已捕获的消息会被重新投递，HTTP 发送方会收到可重试的 `503`，而不是终态的 `500`。`marshal_failed` 丢弃计数器保持不变。
- **设备群目标快照（Preview）。** `createFleetTargetSnapshot` 将设备组中的设备冻结为一个列表，
  `fleetTargetSnapshotMembers` 可分页读取该列表。即使源设备组之后发生变化，快照也会保留它所捕获的设备身份。
  可读取整个租户的读取方看到的是已存储的列表；带范围的读取方只会看到该列表中仍然存在、且当前在其范围内可读的设备。
  每台设备都与其 id、版本标记（incarnation）和令牌一起保存。设备超过 100,000 台的组会被拒绝而不是被截短，
  快照在 24 小时后过期。参见[设备群目标快照](../reference/graphql-api.md#fleet-target-snapshots)。
- **群组成员去重。** 静态群组的 GraphQL `members` 字段现在对每个未被软删除的成员仅返回一次，即使存在重复的成员关系。分页和 `totalRecords` 均按不同成员计算。此错误修复恢复了该字段文档所述的行为，不属于语义变更。在滚动升级期间，客户端对存在重复成员关系的群组分页时，可能分别收到来自新旧两个版本的页面；升级完成后请重新分页。
- **静态组中的设备只作为一次命令目标。** `resolveDeviceGroupTargets` 过去会为每一条指向某设备的成员关系
  各返回一次该设备，因此以两个关系令牌两次加入同一静态组的设备，会在该组的目标中出现两次。现在它只出现一次，
  并使用设备自身的令牌。动态组不受影响。
- **为 kubeconfig 凭据读取设置时限。** 安装现在会拒绝非普通文件的 kubeconfig；如果凭据读取阻塞，将在 15 秒后或取消时停止等待。未完成的读取会导致安装失败，并提示将 `KUBECONFIG` 设置为位于正常响应的文件系统上的可读普通文件。空或缺失的 kubeconfig 保持原有行为。
- **`dcctl install` 和 `dcctl bootstrap` 会建议使用终端界面。** `--ui` 的默认值仍然是 `plain`，因此每次运行的输出、提示和退出方式都与以前完全相同。在交互式终端上不带 `--ui` 运行这两个命令之一时，现在会向 stderr 输出一行提示，建议使用 `--ui=auto` 打开全屏终端界面。提示在以下情况下绝不会输出：给出了 `--ui`（任何值）、使用 `--yes`、`--dev`、`--dry-run` 或 `--output json`、stdin、stdout 或 stderr 被重定向、处于 CI 中，或 `TERM` 为空或为 `dumb`，因此脚本的输出不会改变。传入 `--ui=plain` 可保留文本输出并关闭该提示。参见[安装终端界面](./install-terminal-ui.md)。
- **意图批量变更就绪查询（Preview，内部使用）。** device-management 提供 `intentBulkChangeReadiness`，这是其他五个意图观测查询之外的第六个：按照启动和恢复时检查的条件（本构建可执行 `config.set`、数据库强制执行设备属性写入协议、且该租户没有孤立的设备属性行），判断调用方租户当前能否启动一次 `config.set` 批量变更。与其他查询一样，它只响应主体为平台自动化服务的服务令牌，不写入任何内容，并以 `SEAM_TIMEOUT` 或 `SEAM_BUSY` 拒绝，而不会返回部分结果；无法读取这些条件时 `ready` 为 null。它为 Preview，可能在次版本中变更；本版本中尚无任何组件调用它。
- **意图安全告警。** Device-management 现在导出 `devicechain_devicemanagement_bulk_change_intent_initiated`，统计所有租户和调度状态下发起者以 `intent:` 开头的已存储批量变更。只要存在此类变更，严重告警 `BulkChangesIntentInitiated` 就会立即触发：在此版本中意图只是声明，不会触发任何执行，因此意图绝不能创建批量变更，出现此类变更即说明存在异常。请按照[告警操作手册](https://docs.devicechain.io/deployment/alert-runbook#bulkchangesintentinitiated)识别意图并展开调查。
- **通过 dcctl 更改意图（Preview）。** `dcctl intent create -f FILE`、`edit TOKEN -f FILE`、`publish TOKEN`、`rollback TOKEN --version N`、`suspend TOKEN [--note]`、`resume TOKEN` 和 `retire TOKEN` 使用 `intent:write` 更改租户意图；`publish` 和 `rollback` 还需要 `device:read`。意图文件（`apiVersion: automation.devicechain.io/v1alpha1`、`kind: Intent`）按严格模式读取：未知键或其他类型会在发送任何内容之前被拒绝。`edit` 会提交所读到的草稿摘要，因此期间被修改的草稿会以 `CONFLICT` 被拒绝；该结果会被打印且绝不重试。服务器的所有拒绝代码均原样打印。意图通过 GraphQL 和 `dcctl` 管理，仅限命令行。
- **通过 dcctl 读取意图（Preview）。** `dcctl intent list [--lifecycle]`、`get TOKEN` 和 `versions TOKEN` 使用 `intent:read` 读取租户意图及其已发布版本的所有分页。使用 `-o table` 或 `-o json`。列表将计数标记为期望记录；这些总数统计意图或版本记录，而非设备报告。不支持的实例及升级期间的混合支持情况会明确显示；服务器的拒绝代码会原样保留。
- **单个意图最多针对 10,000 台设备（预览）。** 在本版本中，意图的 `ceiling.maxDevices` 最多为 10,000，并作为 `automationInfo` 报告的限制中的 `maxDevicesPerIntent` 提供。上限更大的规格会以 `INVALID_SPEC` 被拒绝；发布其组成员超过 10,000 的意图会以 `TARGET_REJECTED` 被拒绝，`targetCode` 扩展为 `TARGET_TOO_LARGE`。要覆盖更大的设备群，请针对每个最多 10,000 台设备的组分别发布多个意图。后续版本会提高这一限制。
- **意图观测查询（Preview，内部使用）。** device-management 提供 `configurationKeyStateDigest`、`configurationKeyState`、`groupTargetsIntersect`、`previewIntentBulkChange` 和 `bulkChangeGranteeStanding`：针对某个已发布设备组版本的成员和一个配置键的只读查询，供平台的自动化服务使用。每个查询只响应主体为该服务的服务令牌；个人、具有受限范围的成员和代理会被拒绝。它们不写入任何内容；超出时间预算的语句，或服务并发上限无法接纳的语句，会被拒绝，而不会返回部分结果。它们为 Preview，可能在次版本中变更。发布意图时会调用 `configurationKeyStateDigest` 和 `groupTargetsIntersect`；本版本中尚无任何组件调用其他查询。
- **意图重叠数量（Preview）。** 发布被 `OVERLAPPING_INTENT` 拒绝时，现在会标明另一个意图，并根据期望记录报告同时属于两个冻结目标的设备数量。计数上限为 1,000 台，达到上限时显示**至少 1,000 台**。滚动升级期间，旧版 device-management Pod 可能使数量显示为**未知**；重叠仍会阻止发布。这些计数表示期望记录中的成员关系，并非设备上报的状态。
- **预览意图（预览）。** 自动化区域新增的 `previewIntent` 查询接收一份意图文档，并答复其目标当前的情况：目标中有多少设备、这些设备按其配置文件为该键声明的值类型的分布（配置文件未声明该键的设备计入类型为空的一行），以及有多少设备持有值。它还会答复 `eligibility`：`ELIGIBLE`，或者 `publishIntent` 针对目标、声明或与其他意图的重叠会给出的拒绝代码。每个计数都来自期望记录：即 DeviceChain 为每台设备保存的配置，而非设备上报的数据。
  - **符合条件并不表示一定会发布。** 该答复是一个快照，只涵盖目标、声明和重叠。发布时还会检查租户的被观察设备配额，而预览不读取该配额，因此 `publishIntent` 仍可能拒绝（`QUOTA_EXCEEDED`）。
  - 预览不会存储任何内容。它需要同时具备 `intent:write` 和 `device:read`，并且会拒绝代理或服务令牌（`AGENT_NOT_PERMITTED`）以及仅限于租户一部分的成员。在每个自动化 Pod 中，每个租户同一时间只运行一个预览；同一 Pod 中的第二个预览会以 `CONFLICT` 拒绝，可以重试。有 N 个副本时，同一租户最多可同时运行 N 个预览。它对 device-management 的调用计入 `devicechain_automation_intent_seam_calls_total`。
  - `dcctl intent preview -f FILE [--token TOKEN]`（预览）可在命令行运行该查询。它像 `create` 一样严格读取意图文件，并以表格或 `-o json` 输出目标成员按声明值类型的分布，其中包含 `not declared` 一行。无法被观察的目标的计数显示为 `unknown`（JSON 中为 `null`），绝不会是 0；结论以“符合发布条件”的形式输出，而不是发布一定会成功的承诺。`--token` 指明该文件是哪个意图的草稿，使其自己已发布的版本不会被算作重叠。
- **声明式意图（预览）。** 自动化区域现在提供意图资源：一个意图声明某个已发布的动态设备组应持有的一个配置值。查询 `intent`、`intents` 和 `intentVersions` 需要 `intent:read`；变更 `createIntent`、`replaceIntentDraft`、`publishIntent`、`rollbackIntent`、`suspendIntent`、`resumeIntent` 和 `retireIntent` 需要 `intent:write`，其中 `publishIntent` 和 `rollbackIntent` 还需要 `device:read`。`suspendIntent` 也可以用 `alarm:write` 执行。
  - **在此版本中，意图不会写入设备。** 已发布的意图处于 `SHADOW` 状态：按设计会被观察和报告，从不执行操作；观察工作进程尚未包含在此构建中，任何意图都无法进入 `ACTIVE`。已发布意图的 `SHADOW` 评估及其报告将在后续版本中提供。
  - **无法检查时，发布会被拒绝。** 发布需要 device-management 对目标以及同一键和类别上其他每个有效意图的答复；存在重叠时拒绝（`OVERLAPPING_INTENT`），任何答复缺失时也拒绝（`DEPENDENCY_UNAVAILABLE`）。从 v1.10 升级期间，如果发布请求到达旧版本的 device-management Pod，会以 `DEPENDENCY_UNAVAILABLE` 拒绝；请在升级完成后重新发布。指标 `devicechain_automation_intent_seam_calls_total{op,result}` 按结果统计发布向 device-management 发起的每次调用，包括每次重试。服务令牌签发失败时并未调用观测接口，因此不计入该指标；`deadline` 表示发布截止时间已到，调用方取消则计为 `error`。
  - 只有人员可以更改意图：所有变更都会拒绝代理或服务令牌（`AGENT_NOT_PERMITTED`）。一个租户最多持有 50 个未退役的意图。没有删除操作：已退役意图的令牌永远不会被重用。
  - 升级时，自动化区域的数据库会新增五张表，由两个只做添加的迁移创建：`intents`、`intent_versions` 和 `intent_events` 保存意图资源，`intent_runtime` 和 `intent_plans` 是为观察工作进程准备的存储基础（每个意图的调度和认领记录，以及只追加的评估记录）。**在此构建中没有任何工作进程写入后两张表**，它们会保持为空：已发布的意图会被保存并在发布时检查，但目前还没有任何组件会对照设备评估它或对其进行报告。
- **当设置了写入协议默认值时，意图批量变更就绪查询现在返回 `false`。** `intentBulkChangeReadiness` 会检查与启动批量变更时相同的数据库级和角色级设置。在数据库上（或在该数据库中的某个角色上）为 `devicechain.attr_protocol` 设置的默认值会让每个写入方都被视为协议写入方，因此只要存在这样的默认值，批量变更就会拒绝启动。此时查询现在返回 `ready: false`（此前可能返回 `true`），移除该默认值后会再次返回 `true`。
- **为更精简的最新 STRING 读数存储做准备。** 设备状态可从通过摘要关联的独立表中读取长文本。在本版本中，写入仅在主行保留完整文本，避免再次写入长文本。独立表和读取逻辑为后续版本的写入方式做好准备，届时长文本将存储在主行之外，并清空主行中的副本。GraphQL、MCP 和仪表板仍返回完全相同的完整文本，最大为 4096 字节。
- **租约交接现在可见。** 任一时刻只在一个 Pod 上运行的工作（每个 DETECT 分组、Sparkplug 和 LwM2M 适配器、每个外部 MQTT 来源）现在会报告谁持有其租约以及租约如何易手：`lease_held`、按干净或不干净交接区分的 `lease_acquisitions_total`、`lease_standby_refusals_total`、`lease_acquire_errors_total`、`lease_renew_failures_total`、`lease_ownership_lost_total` 和 `lease_releases_total`，均位于每个使用租约的服务之下。消息仪表板新增 *Partition leases and handovers* 一行，把等待轮换的备用 Pod 与真正的故障区分开。参见[分区租约与交接](./observability.md#lease-handovers)。
- **`propose_alarm_action` 现在会拒绝不完整的结果，而不是报告成功。** 当平台对告警提案的答复缺失、没有状态或裁决，或者报告了已存储的提案（待审批或已存在）却没有返回该提案时，该 MCP 工具现在会拒绝此次调用（与 `propose_command` 此前的行为一致），并且不记录任何平台决定。此前它会报告成功并记录一次批准。代理无需改动；完整的答复行为与之前完全相同。
- **租约仪表板覆盖情况。** 当并非所有 Pod 都上报租约指标时，消息仪表板的“Leases nobody holds”和“Leases held”面板会显示 **Unknown**，包括从旧版本滚动升级期间。只有在所有 Pod 均上报指标且部署副本数可用时，面板才会判定租约持有数为零。
- **MQTT 会话 bucket 写满之前发出告警。** 键值 bucket `dc_mqtt_session_discriminators` 记录每台设备用过的带后缀 client id，其中的条目不会过期。它写满后，所有租户中使用之前未用过的 client id 连接的设备都会被拒绝。device-management 现在以 `devicechain_devicemanagement_callout_session_index_fill_ratio`（0 到 1，相对于其字节上限）报告该 bucket 的填充程度，并以 `devicechain_devicemanagement_callout_session_index_sample_failures_total` 统计无法读取它的采样次数。新告警 `DeviceMqttSessionIndexNearFull` 会在该 bucket 填充超过 80% 并持续 15 分钟时触发。要腾出空间，请调大 `instance.config.infrastructure.nats.kvStateMaxBytes`。
- **NATS 启动。** 启动错误中不再显示内嵌凭据的消息代理 URL。身份连接始终使用自己的登录凭据。
- **安装程序的上下文检查有了等待上限。** 当 kubeconfig 位于不可用的挂载点上时，预检现在会显示一项未解决的必需检查，而不再无限期地运行。退出会立即取消等待；在原来的读取仍被阻塞时，Recheck 不会再发起新的加载。挂载点恢复后，Recheck 可以重新加载上下文。在此之前，本地安装同样无法点击 Continue；选择其他上下文时也会等待同一个有上限的加载，而不会使界面卡住。
- **在 Linux 上，安装预检的建议性检查会清理凭据插件遗留的进程。** 终端界面的现有集群检查运行 kubeconfig 的 exec 凭据插件时，插件启动的某个进程如果脱离了自己的会话并清空了环境变量，以前会在检查结束后继续运行。现在，在插件退出、检查被停止或 `dcctl` 本身被终止时，这类进程会与插件的其余进程一起结束。清理有大约一秒的时间限制。如果清理无法确认所有进程都已结束（因为时间用完，或者执行清理的进程本身被终止），检查会将该插件报告为失败，而不是视为一次干净的运行，此时遗留的进程仍可能在运行。macOS 上没有这种清理：插件在独立会话中启动的进程仍可能在检查结束后继续运行，与之前相同。
- **耗时的服务查询遵循配置的超时时间。** 当响应头在 30 秒之后、但在查询超时时间内到达时，规则推理和自动化服务调用现在可以正常完成。令牌签发保留现有的超时限制。
- **Sparkplug 摄取会说明丢弃消息的原因。** 新增计数器 `ingest_drops_total{reason}`，按原因拆分 `ingest_failures_total`：`backpressure`、`retry_exhausted`、`queue_full`、`shutdown`、`no_publisher` 和 `unplaced`（租户没有有效的分片组放置，这不是背压，也不会触发新增警报）。`ingest_failures_total` 保持不变，仍统计每一次丢弃。新增的 `SparkplugIngestBackpressureDropping` 警告会在背压导致消息被丢弃持续 15 分钟时触发，这意味着 inbound-events 流的某个读取方落后，而其他一切正常。按原因拆分的序列自启动起即以 0 导出，因此无需修改任何仪表板或规则。
- **忽略就绪保持的启动端点。** 每个服务现在都在运维端口（8083）上提供 `/startupz`。它的应答与 `/readyz` 相同，区别在于服务可以暂时把自己的 Pod 移出 Service 端点，而不会导致 `/startupz` 失败。启动探针失败会重启容器，因此读取这种保持的启动探针会把它变成重启循环。chart 只为使用这种保持的区域把启动探针指向 `/startupz`，目前即自动化区域（预览）。其他所有区域的启动探针仍指向 `/readyz`，因此它们的 Pod 规格不变，也没有任何配置值发生变化。
- **文本读数的吞吐量适用范围。** 公布的吞吐量数据以每个文本（`STRING`）读数值不超过 1 KiB（1,024 字节）为前提。现有单值上限保持不变，平台仍接受并存储该上限内的更长文本。持续发送较大的文本值会降低部署可持续达到的吞吐量；请按此类工作负载规划容量，或避免在高频读数中使用长文本。
- **终端界面现在用 `y` 确认每一次批准。** 在 `dcctl install --ui=tui`、`dcctl bootstrap --ui=tui` 和 `dcctl setup local` 中，**Approve and install** 和 **Approve and create the instance** 现在会在运行任何内容之前再询问一次：只有 `y` 表示同意，而且要在该问题显示片刻之后才有效；`n`、Esc 或 Enter 会返回审核页面。`y` 在之前的任何屏幕上都不是操作键，因此在终端仍显示之前屏幕时按下的键（例如在缓慢或卡住的终端上多按的一次 Enter）不再能批准安装。没有任何标志或命令发生变化；使用 `--yes` 的运行仍然无需人工值守。
- **终端界面回退提示。** 向 `dcctl install` 或 `dcctl bootstrap` 传入 `--ui=tui` 后，如果无法启动终端界面，
  dcctl 会在 stderr 中打印一行，说明为何继续使用纯文本输出。
- **只有在重新创建的自动化区域凭据已生效后，`dcctl upgrade` 才会报告实例已升级。** 以前，当自动化区域的服务令牌凭据 Secret 缺失、由 `dcctl upgrade`（或 `dcctl bootstrap`）新建一个时，user-management 会继续使用旧值进行校验，直到 Kubernetes 刷新挂载的 Secret（最长约两分钟），而 dcctl 此时已经报告实例就绪。在这段时间内，自动化区域无法获取服务令牌，并会拒绝租户工作。现在 user-management 和自动化区域的 pod 都带有该 Secret 的标记，因此新凭据会在发布过程中重启这两者，命令只有在它们就绪后才报告成功。未改动该 Secret 的运行不会重启任何内容。首次升级到此版本时会添加该标记，这会在升级其余部分的同时重启这两个 Deployment。
- **数据库登录诊断。** 当仅验证模式的服务无法通过 PostgreSQL 身份验证时，启动错误现在会指出被拒绝的数据库登录角色，并说明 `dcctl upgrade` 会重新创建该角色。恢复后，请运行 `dcctl upgrade`，修复该功能区域的登录角色和凭据。

## 较早版本 {#older-releases}

新增次版本发布线时，最早一条完整记录的发布线会以简短条目移到此处。每个条目链接到该版本文档中的完整说明（保持其发布时的内容），以及其 GitHub 发布页面。所有版本都列在 [GitHub Releases](https://github.com/devicechain-io/devicechain/releases) 上。

### v1.10.0 — 设备可接受批量变更，指标可携带文本，安装可以引导完成 {#v1100-upgrade}

<a id="v1101-upgrade"></a><a id="v1101-before-upgrade"></a><a id="v1101-whats-new"></a><a id="v1100-before-upgrade"></a><a id="v1100-whats-new"></a><a id="v1100-install-terminal-ui"></a>

完整说明：[v1.10 文档](/1.10/deployment/releases-and-upgrades#v1100-upgrade)。GitHub 发布：[v1.10.1](https://github.com/devicechain-io/devicechain/releases/tag/v1.10.1), [v1.10.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.10.0)。

### v1.9.0 — 更新按批次推出，工具会先检查实例所提供的能力 {#v190-upgrade}

<a id="v190-before-upgrade"></a><a id="v190-whats-new"></a>

完整说明：[v1.9 文档](/1.9/deployment/releases-and-upgrades#v190-upgrade)。GitHub 发布：[v1.9.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.9.0)。

### v1.8.0 — 维护窗口暂存告警通知，投递可安然度过中断 {#v180-upgrade}

<a id="v180-before-upgrade"></a><a id="v180-whats-new"></a>

完整说明：[v1.8 文档](/1.8/deployment/releases-and-upgrades#v180-upgrade)。GitHub 发布：[v1.8.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.8.0)。

### v1.7.0 — 删除会传达到每个服务，会话可安然度过中断 {#v170-upgrade}

<a id="v171-upgrade"></a><a id="v171-before-upgrade"></a><a id="v171-whats-new"></a><a id="v171-rollout-identity"></a><a id="v170-before-upgrade"></a><a id="v170-whats-new"></a><a id="v170-deletion-announcements"></a><a id="v170-deleted-anchor-shares"></a><a id="v170-deleted-device-alarms"></a><a id="v170-deleted-device-commands"></a><a id="v170-deleted-device-state"></a><a id="v170-deleted-device-updates"></a><a id="v170-deleted-entity-anchors"></a><a id="v170-shard-groups"></a>

完整说明：[v1.7 文档](/1.7/deployment/releases-and-upgrades#v170-upgrade)。GitHub 发布：[v1.7.1](https://github.com/devicechain-io/devicechain/releases/tag/v1.7.1), [v1.7.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.7.0)。

### v1.6.0 — 更严格的权限检查，代理重载时设备保持连接 {#v160-upgrade}

<a id="v160-before-upgrade"></a><a id="v160-values-commands"></a><a id="v160-broker-reload"></a><a id="v160-detection-stream-location"></a><a id="v160-solar-campaign-position"></a><a id="v160-action-authorities"></a><a id="v160-rule-ceiling"></a><a id="v160-review-deleters"></a><a id="v160-no-escalation"></a><a id="v160-device-relationship-refused"></a><a id="v160-new-relationship-event"></a><a id="v160-device-uplink-guessing"></a><a id="v160-http-credentials"></a><a id="v160-credential-resupply"></a><a id="v160-signing-key-follow"></a><a id="v160-nginx-snippets-off"></a><a id="v160-ops-port"></a><a id="v160-destroy-instance-name"></a><a id="v160-mcp-memory"></a><a id="v160-mcp-discovery"></a><a id="v160-api-checks"></a><a id="v160-command-holds"></a><a id="v160-campaign-planning"></a><a id="v160-tenant-fairness"></a><a id="v160-escalation-clock"></a><a id="v160-sparkplug-limits"></a><a id="v160-entity-attributes"></a><a id="v160-nats-shard-groups"></a><a id="v160-backup"></a><a id="v160-console-dashboards"></a><a id="v160-console-tab-session"></a><a id="v160-authoring-tools"></a><a id="v160-npm-deprecations"></a><a id="v160-decoder-redelivery-budget"></a><a id="v160-invalid-failures-name-the-device"></a><a id="v160-agent-metrics"></a><a id="v160-other-changes"></a><a id="v160-going-back"></a>

完整说明：[v1.6 文档](/1.6/deployment/releases-and-upgrades#v160-upgrade)。GitHub 发布：[v1.6.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.6.0)。

### v1.5.0 — 自动化变更先评审，代理审批绑定登录会话 {#v150-upgrade}

<a id="v150-before-you-upgrade"></a><a id="v150-dcctl"></a><a id="v150-configuration"></a><a id="v150-input-limits"></a><a id="v150-tightenings"></a><a id="v150-automation-review"></a><a id="v150-agent-actions"></a><a id="v150-lorawan"></a><a id="v150-observability"></a><a id="v150-concurrent-edits"></a><a id="v150-other-changes"></a><a id="v150-going-back"></a><a id="v150-known-issues"></a>

完整说明：[v1.5 文档](/1.5/deployment/releases-and-upgrades#v150-upgrade)。GitHub 发布：[v1.5.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.5.0)。

### v1.4.0 — LoRaWAN 确认下行、通过 MQTT 发送设备自有载荷，以及标明设备的通知 {#v140-upgrade}

完整说明：[v1.4 文档](/1.4/deployment/releases-and-upgrades#v140-upgrade)。GitHub 发布：[v1.4.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.4.0)。

### v1.3.0 — 命令可送达 HTTP 和 LoRaWAN 设备，投递留下凭据 {#v130-upgrade}

<a id="v130-token-audience"></a>

完整说明：[v1.3 文档](/1.3/deployment/releases-and-upgrades#v130-upgrade)。GitHub 发布：[v1.3.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.3.0)。

### v1.2.0 — 租户自行编写的载荷解码器，以及会结束会话的证书吊销 {#v120-upgrade}

完整说明：[v1.2 文档](/1.2/deployment/releases-and-upgrades#v120-upgrade)。GitHub 发布：[v1.2.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.2.0)。

### v1.1.0 — 摄取每个事件更省 CPU，集群外的设备可通过 MQTT 接入 {#v110-upgrade}

<a id="v110-ingest"></a>

完整说明：[v1.1 文档](/1.1/deployment/releases-and-upgrades#v110-upgrade)。GitHub 发布：[v1.1.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.1.0)。

### v1.0.0 — 首个稳定版本，数据库故障时事件被保留，Traefik 成为默认入口 {#v100-upgrade}

完整说明：[v1.0 文档](/1.0/deployment/releases-and-upgrades#v100-upgrade)。GitHub 发布：[v1.0.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.0.0)。

<a id="v0270-upgrade"></a><a id="v0260-upgrade"></a><a id="v0252-upgrade"></a><a id="v0251-upgrade"></a><a id="v0250-upgrade"></a><a id="v0240-upgrade"></a><a id="v0230-upgrade"></a><a id="v0220-upgrade"></a><a id="v0220-packages"></a><a id="v0211-upgrade"></a><a id="v0210-upgrade"></a><a id="v0200-upgrade"></a><a id="v0190-upgrade"></a><a id="v0180-upgrade"></a><a id="v0170-upgrade"></a><a id="v0160-upgrade"></a><a id="v0150-upgrade"></a><a id="v0120-upgrade"></a>

`v1.0.0` 之前的版本不在此列出。其说明见 [GitHub Releases](https://github.com/devicechain-io/devicechain/releases)，以及仓库中各版本的标签。

## 数据持久性 {#data-durability}

数据库层刻意与应用**生命周期独立**。两个数据库作为带销毁保护的独立基础设施提供，因此升级、重新安装或卸载*应用*从不触及数据库。这是常见情况，也是安全的。

:::caution 从基础设施配置移除数据库是另一种操作
保护规则只在数据库*位于*基础设施配置时保护它。一旦从配置中*移除*便不再保护：移除的资源不再受配置声明规则覆盖，移除计划会成功。数据库集群还拥有自己的卷，因此移除数据库会带走数据，而不会留下未挂接的卷。

不要通过编辑基础设施配置移除数据库来替换它。

升级在数据库迁移到 Operator 之前创建的实例，是会遇到此问题的情况，计划阶段会拒绝而不冒险。先导出两个数据库，再用 `--allow-legacy-db-removal` 重新运行 `dcctl install` 处理关系数据库，并带此参数 bootstrap 处理事件存储——此参数只是声明你已处理数据，不验证任何内容。对于本地实例，重建更简单，并刻意丢弃数据：销毁实例、重建集群、再 install 和 bootstrap，见 [v0.16.0 及更早构建的实例](#pre-declaration-recreate)。
:::

这是运行卷的持久性，不能替代生产基础设施提供的计划备份和时间点恢复。参见[部署与 Operator](./kubernetes-operator.md)，了解基础设施层与应用层如何分离。
