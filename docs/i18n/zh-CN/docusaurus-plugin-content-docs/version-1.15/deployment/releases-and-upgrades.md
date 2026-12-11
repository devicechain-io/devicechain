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

- **[v1.15](#v1150-upgrade)**: [v1.15.0](#v1150-upgrade)
- **[v1.14](#v1140-upgrade)**: [v1.14.0](#v1140-upgrade)
- **[v1.13](#v1130-upgrade)**: [v1.13.0](#v1130-upgrade)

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

### v1.15.0 — 权限检查跟随登录会话，Instance API 的基础工作以预览版提供 {#v1150-upgrade}

#### 升级到 v1.15.0 前 {#v1150-before-upgrade}

- **先升级集群，并使用本版本的 dcctl。** 对于由 `dcctl` 管理的实例，请使用 v1.15.0 的 `dcctl` 按集群设置运行 `dcctl install`，再对每个实例运行 `dcctl upgrade`，详见[滚动升级](#rolling-upgrades)。对于仅用 chart 安装的实例，请按[升级仅用 chart 安装的实例](#chart-only-upgrade)操作。
- **dcctl 错误输出更安全。** 在登录或发出 GraphQL 请求时，dcctl 不再重复服务器返回的错误文本，因为这些文本可能回显请求内容（例如凭据）。HTTP 失败会报告端点和 HTTP 状态。GraphQL 拒绝会报告 DeviceChain 提供的错误代码，并为 dcctl 可识别的代码显示固定说明；对于未知或缺失的代码，则显示通用的拒绝说明。在 dcctl 输出中匹配服务器消息的脚本应改为匹配错误代码或 HTTP 状态。
- **执行器（Preview）：已批准的版本与执行器协议 2。** 集群内执行器现在会以 `ReleaseNotAllowed` 拒绝 Bootstrap 或 Upgrade 请求，除非请求在新的 `spec.release` 字段中指明其版本，且该版本已在注册上获批。`dcctl executor releases allow` 批准你所运行的 `dcctl` 自身的版本，并把该版本 chart 与镜像的摘要记录在 `ExecutorEnrollment/cluster` 新的 `spec.approvedReleases` 字段下。批准不可编辑或删除。正式发布的 `dcctl` 现在会在 `dcctl version` 新增的 `manifest:` 行显示其版本制品列表的摘要。本版本的 `dcctl executor enroll` 声明执行器协议 2，因此请用它注册本版本的执行器镜像：较早版本的执行器镜像会把该注册报告为 `ProtocolUnsupported`，且不对任何请求作出裁决。注册的协议版本只升不降，且批准要求协议 2，因此集群会拒绝上一版本的 `dcctl executor enroll`。该命令通常会在做出任何更改之前停止，因为集群的 operator 不是它所预期的那个；如果 operator 不带身份标识，它可能在集群拒绝注册之前就已把执行器指向自己的镜像，再次运行本版本的 `dcctl executor enroll` 即可恢复。在本 Preview 中，执行器仍不执行任何操作。
- **使用 `instance.existingSecret` 的实例：`dcctl upgrade` 不会替您准备配置 Secret 的挂载副本。** 本版本新增可选的 Chart 值 `instance.configMountSecret`（见下文），但 `dcctl upgrade` 只会读取外部的 `dci-<id>-config` Secret，并在 `instance` 条目无法解析或 `instance-runtime` 条目无效时拒绝升级；它不会为其创建版本化挂载副本，也不会设置该值。请像以前一样保持该 Secret 为最新：它需要 `instance` 和 `instance-runtime` 两个条目，且 `instance.existingSecretChecksum` 必须是 `instance-runtime` 的 sha256，即 64 个小写十六进制字符。除非您已自行创建了副本，否则请让 `instance.configMountSecret` 保持为空。
- **设置 `spec.recovery` 之前。** 请安装更新后的 Instance CRD，并使用随本版本发布的 `dcctl`。为保留恢复策略，上一版本的 `dcctl` 会拒绝写入包含恢复字段的声明，包括引导和升级期间的写入。

- **升级期间的设备状态和通知策略。** 在滚动升级期间，v1.14 的 device-state 或 notification-management 副本在复用迁移前预编译的语句读取设备状态或通知策略时，可能报告 `cached plan must not change result type`；每条这样的语句在每个数据库连接上失败一次，之后会被重新预编译。请重试该请求，或将其发送到已升级的副本。
- **为升级到 v2.0 做准备。** 如果实例由 ingress-nginx 提供入口服务，请按 [Gateway 切换指南](./ingress-cutover.md) 操作，并在移除控制器前验证现有主机名可通过 Gateway 访问。如果客户端凭据请求发送 `resource`，请更新客户端，显式发送其所需权限的 `scope`。请将备份凭据从 `endpointUrl` 迁移到提供方的独立凭据设置中，并使用不含用户信息、查询参数或片段的端点 URL。在升级到 v2.0 前，请用更新后的设置验证备份和恢复。
- **首次安装时如有多个 device-management 副本，启动不再挂起。** 在 v1.14 及更早版本中，同时启动的两个服务 pod 可能永远互相等待：一个 pod 持有模式迁移锁并以不阻塞写入的方式构建索引，而该构建会等待数据库中所有更早的未结束语句，其中包括另一个 pod 对同一把锁的等待。随后这些 pod 会因启动探针反复重启，全新的 v1.14 高可用安装可能出现 device-management pod 持续崩溃重启。现在 pod 以不保持任何未结束语句的重试方式等待迁移锁，因此索引构建等待它的时间不会超过一次短暂的加锁尝试。持有该锁的本版本 pod 还会取消以这种方式拖住索引构建的旧版本 pod；该旧 pod 会重启（在索引构建期间可能不止一次），迁移完成后即可正常启动。仍在等待该锁的本版本 pod 也会这样做。取消其他会话取决于服务所用数据库角色的权限：PostgreSQL 允许超级用户取消任何会话，其他角色只能取消自己所属的非超级用户角色的会话（或通过 `pg_signal_backend` 角色）。如果该角色没有此权限，pod 会记录无法取消等待者并继续运行，在两个 v1.14 pod 以这种方式卡住时开始的升级不会自行恢复：请使用下面的单副本变通办法。如果持有迁移锁的数据库会话在迁移运行期间结束（例如数据库故障切换），pod 现在会在几秒内取消迁移，启动失败并重试，而不会与下一个获得该锁的 pod 同时继续运行。**在 v1.14 上**，如果首次安装时 device-management pod 持续崩溃重启，请将 device-management 缩容到 1 个副本，直到其迁移完成且 pod 就绪，然后再扩容回去。
- **MQTT 5 预览版的代理登录哈希必须使用 04 至 31（含）的 bcrypt 成本因子。** MQTT 5 监听器是本版本不会部署的预览版代码，仅用于设置代理拓扑的 Chart 值 `brokerAdmin.mqtt5Preview` 默认关闭；保持其关闭的安装或升级不受影响。设备继续使用平台代理端点。如果您自行设置 OpenTofu 输入 `nats_mqtt5_preview`，且其中某个登录哈希使用超出此范围的成本因子，运行会停止。dcctl 生成的哈希已符合此要求。如果您提供的哈希使用了不受支持的成本因子，请在再次设置该输入前使用 04 至 31 的成本因子对现有登录密码重新计算哈希。仅将哈希替换为另一个密码的哈希，会使仍使用当前密码的 Pod 无法登录。
- **格式错误的代理登录哈希会在安装或升级时被拒绝。** 各区域的代理登录哈希现在按完整的 bcrypt 哈希进行校验（`$2a$`、`$2b$` 或 `$2y$`，04 至 31 的成本因子，后接 53 个字符），而不再只检查 `$2` 前缀，因为代理无法用不是可用 bcrypt 哈希的存储值完成登录认证。`dcctl` 写入的哈希已满足要求，因此有效的实例无需任何操作；手工提供且不是完整 bcrypt 哈希的 `nats_login_password_bcrypts` 值现在会因校验错误而中止运行。请改用 `dcctl` 的输出。
- **现在有两个环境变量名称只由 Chart 设置。** 功能区的 `extraEnv` 不能再设置 `DC_POD_UID`（任何功能区）或 `DC_REPLAY_WRITER_ROLLOUT`（`event-management`）。Chart 会自行设置这两个变量，分别取自 Pod 自身的 UID 和 Deployment 的更新策略，而同名的后续条目会替换它们。设置了其中任何一个的版本将无法渲染，并会指出该条目：请在升级前删除它。此前没有任何版本设置 `DC_POD_UID`，因此 `dcctl upgrade` 会从其沿用的 `lwm2m-ingest` 和 `sparkplug-ingest` 值中丢弃该名称的条目，并打印被丢弃的条目。但如果某个 LwM2M 身份的 `pskEnv`、某个 Sparkplug 源的 `passwordEnv` 或另一个 `extraEnv` 条目（通过 `$(DC_POD_UID)`）读取 `DC_POD_UID`，`dcctl upgrade` 会在做出任何更改之前拒绝升级，因为该身份或源届时得到的将是 Pod 的 UID，而不是其凭据。如果 `--sparkplug-source` 文件中的 `broker.passwordSecretRef` 读取实例根密钥（根密钥 Secret，或实例配置 Secret 及名称形如其副本的 Secret 中的 `instance` 条目），也会在做出任何更改之前被拒绝，`--dry-run` 下同样如此：请将其指向保存代理密码的 Secret。要完成升级，请使用 `--lwm2m-identities` 重新提供身份，或使用 `--sparkplug-source` 重新提供源，也可以用 `--withdraw-lwm2m-identities` 或 `--withdraw-sparkplug-sources` 将其撤回。名称形如版本化挂载副本（`dci-<id>-config-mount-` 加 16 个小写十六进制字符）的 `extraSecrets` 条目仍然被接受，除非该名称的 Secret 是 `dcctl` 准备的副本，或是 `instance.configMountSecret` 所选的副本。对这类名称的 Secret 中 `instance` 条目的 `extraEnv` 引用在任何渲染中都会被拒绝，因为无法访问集群的渲染（如 `helm template` 或 Argo CD）无法将该 Secret 与包含实例根密钥的已准备副本区分开。在 `dcctl upgrade` 中，如果该引用沿用自 `lwm2m-ingest` 或 `sparkplug-ingest`，请重新提供身份或源（或将其撤回）：`dcctl` 随后会自行写入该功能区的 `extraEnv`。
- **自动化审查的批准现在与给出批准的账户绑定。** 有人批准自动化审查时，DeviceChain 会记录是哪个账户批准的，受保护的发布会检查同一账户是否仍然符合条件。批准人退出登录后，批准仍然有效。当该账户的所有会话被终止时，批准不再有效：邮箱被删除后重新创建、密码或第二因素被设置或重置、账户被禁用，或管理员将其从所有位置注销。如果在其批准的审查仍在等待其他批准时发生这种情况，此人可以再次批准，新的批准将取代之前的批准。升级前给出的批准仍按以前的方式检查。在升级期间，批准审查可能会被拒绝并提示不可用，直到所有 user-management Pod 都运行新版本；部署完成后请重新批准。出于同样的原因，当已升级的 device-management 仍连接到 v1.14 的 user-management Pod 时，使用本版本给出的批准发布受保护的配置文件可能会被拒绝并返回 `REVIEW_UNAVAILABLE`；不会发布任何内容，审查也不会被消耗，请在所有 user-management Pod 都运行新版本后重试发布。
- **关联单点登录账户现在与发起关联的浏览器绑定，且通过邀请设置的密码必须先重新登录。** `beginSsoLink` 现在会在其响应中设置一个短时有效的 HttpOnly Cookie，身份提供方返回时只在持有该 Cookie 的浏览器中关联账户：在一个浏览器中发起、在另一个浏览器中打开的地址会以 `error=link_browser_mismatch` 被拒绝，不会关联任何账户。请从将要访问其返回地址的浏览器中调用 `beginSsoLink`；从其他位置调用再把地址交给浏览器的客户端将无法再完成关联。密码是通过接受邀请设置的账户，还必须再次提供密码才能关联，如果启用了第二因素，还需要身份验证器中的验证码或一个恢复码：`beginSsoLink` 接受新的可选参数 `password` 和 `mfaCode`，缺少时以 `SSO_LINK_STEP_UP_REQUIRED` 或 `SSO_LINK_MFA_REQUIRED` 拒绝（密码或验证码错误时为 `SSO_LINK_STEP_UP_FAILED`）。当服务器要求时，控制台会提示输入两者。一个浏览器同时只能有一个进行中的关联：发起第二个会替换第一个的绑定，第一个返回时会得到 `error=link_browser_mismatch`。**滚动升级期间：** 旧版本 Pod 既不绑定浏览器，也不要求重新验证，因此在旧版本 Pod 上发起并返回的关联会像以前一样完成，密码来自邀请的账户也是如此：当不再有旧版本 Pod 提供 API 时，重新验证规则即完全生效，浏览器绑定规则最多在此后 10 分钟完全生效，详见下文。在旧版本 Pod 上发起、返回到已升级 Pod 的关联会在没有浏览器绑定的情况下完成，除非该账户的密码来自邀请，此时会以 `error=link_step_up_required` 被拒绝，需要重新发起；这种情况最多持续到最后一个旧版本 Pod 停止后 10 分钟。在已升级 Pod 上发起、返回到旧版本 Pod 的关联不会关联任何账户：旧版本 Pod 无法识别它，需要重新发起。当控制台携带密码发起关联的请求到达旧版本 Pod 时，会显示“服务正在升级。请稍后重新尝试关联。”。在错误浏览器中返回到旧版本 Pod 的关联仍会被消耗，无论送达哪个地址，而已升级的 Pod 会将其保留给正确的浏览器；需要重新发起。计划在下一个次要版本中拒绝任何未绑定浏览器的关联。
- **滚动升级期间的单点登录。** 上一版本的 Pod 与已升级的 Pod 共用登录码存储，但不会写入或检查新增的链接和会话纪元字段。因此，由这类 Pod 写入或兑换的登录码不会绑定到其解析时所经过的确切身份链接，兑换前一分钟内发生的会话撤销也不会使其失效。该窗口在最后一个上一版本 Pod 停止后 60 秒（另加 10 秒宽限）关闭，此后不再能兑换缺少这些字段的登录码。连接管理在整个滚动升级期间保持可用，因此如果在两个版本的 Pod 同时运行期间删除了某个连接或更改了其租户列表，请在升级完成后检查该连接的受管成员关系，并更正有误的项。确认第二因素注册时，上一版本的 Pod 与已升级的 Pod 之间也可能发生死锁；PostgreSQL 会中止其中一方，用户会看到一次失败。请再次确认；如果仍然失败，请在升级完成后再确认。

#### v1.15.0 新增内容 {#v1150-whats-new}

- **使用 `dcctl usage export` 导出租户每日事件用量。** 选择最长 366 天的 UTC 日期范围，将所有已注册租户或与指定令牌完全匹配的单个租户的用量导出为 CSV 或 JSON。如果某个选中租户的清除已经开始（无论在导出前还是导出期间），导出会失败且不写出任何内容。导出结果包含各租户当前的套餐等级。`complete=true` 的记录表示其 24 个小时汇总均已定稿；在某小时定稿之后才存储的事件不会被计入，因此该数字对汇总而言是最终值，但不保证包含每一个已存储的事件。请在清除租户前导出计费历史。
- **批量变更证据下载与其来源的登录会话绑定。** 现在，下载在发送任何内容之前，除了检查调用者的成员资格和权限外，还会检查调用者令牌所属的登录会话是否仍然有效。一旦用户退出登录，或其账户的会话被终止，使用该登录会话的令牌进行的证据下载或导出检查都会被拒绝，即使令牌尚未过期。重新登录即可恢复访问。
- **执行器（Preview）：Bootstrap 请求会声明它将安装的内容。** Bootstrap 的 `InstanceOperation` 现在带有一个封闭的 `spec.bootstrap` 块：一个 profile、一个 size 以及可选的额外功能区域，除此之外别无其他。在版本检查通过之后，对于没有该块或包含执行器不认识的选项的 Bootstrap，执行器会以 `BootstrapInputInvalid` 拒绝；若该块的 profile 和额外区域解析出的某个区域在登记中已批准的版本里没有镜像，则以 `BootstrapInputInvalid` 拒绝；它会把所接受选项的摘要记录在新的 `status.inputDigest` 中，该字段与裁决一同固定，之后不能更改；若请求可选的 `spec.bootstrapDigest` 对应的是其他选项，执行器会以 `BootstrapDigestMismatch` 拒绝。该块要求执行器协议 2，请求创建后不可更改。在本 Preview 中，执行器仍不执行任何操作。
- **本版本中失败事件重放仍处于锁定状态。** 本版本会发布后续版本用于激活重放的重放清单制品，但发布这些制品并不会开启重放。重放仍不可用：`dcctl` 和 Chart 拒绝启用它，服务会忽略实例配置中的 `infrastructure.messaging.failedEventReplay` 设置（值为 `true` 时 `dcctl` 会拒绝安装和升级，Chart 值 `failedEventReplayEnabled` 为保留项，必须保持 `false`），GraphQL 变更 `replayFailedEvents` 也会被拒绝；查询 `failedEventReplay` 仍可读取已有重放任务的状态。请让这两项设置保持关闭或不设置；无需任何操作。失败事件的来源信息（`dcctl events failed --provenance`）不受影响。
- **提供方的登录状态查询（预览）。** 实例管理 API 新增 `identitySessionStanding`，用于报告某个身份令牌所属的登录是否仍然可用：该登录未被登出或过期，且此后该身份未被删除、禁用或全部登出。只有舰队管理器自身的服务令牌可以调用它，且只能使用为其提供的确切查询。该令牌无法调用任何其他管理操作。其他任何调用方都会被拒绝，包括超级用户。
- **用于外部提供的实例配置 Secret 的版本化挂载的 Chart 值。** Chart 新增了一个可选值 `instance.configMountSecret`，仅与 `instance.existingSecret` 一起使用。它指定 `dci-<id>-config` Secret 的一个版本化副本，名称为 `dci-<id>-config-mount-` 加 16 个小写十六进制字符，Pod 挂载该副本而不是原始 Secret。副本需要您自行创建并设置该值；本版本中 `dcctl upgrade` 不会准备它。原始 Secret 保留其名称、两个条目和原始根密钥，`dcctl` 仍通过读取它来查找实例。留空则不做任何更改。
- **Instance API 预览。** 两个 Instance API 版本都支持在 `spec.recovery` 中填写可选的带版本备份策略和密钥托管策略引用。提供方 API 预览支持查看实例清单和审核仅观察模式的纳管计划。它以独立的 `fleet-provider` 命令运行，该命令不在本版本的发布产物之中，尚未打包供安装；如需试用，请从源码树构建，并参照其旁的 README。清单中的每个实例都会显示就绪状态观测是否对应当前声明；已有观测时，还会显示观测时间及其距今时长。预览版不提供可执行操作。纳管计划可解析记录为本版本或 v1.14.0 的实例。提供方请求携带的身份令牌除身份的当前化身外，还必须指明其登录会话（`sid` 声明）；缺少登录会话 ID 的令牌会被以 HTTP 401 拒绝，自定义验证器给出的、缺少该 ID 的执行者同样会被拒绝。user-management 签发的每个身份令牌都带有该声明，因此其已签发的令牌不会因此被新拒绝。提供方授权除登录名外还绑定身份的当前化身，因此当身份被删除后重新创建、被禁用、被全部登出，或其密码或第二因素被设置或重置后，该授权对此后签发的令牌不再生效。变更前签发的令牌在过期前仍然有效。出现上述任一情况后，请重新授权。
- **在复制的消息层上，退出登录立即生效。** 当消息层以多个副本运行时，退出登录现在会在下一次令牌刷新、租户选择或会话检查时立即生效，无需等待所有副本应用该操作。此前，这些检查中的某一次可能由尚未应用退出登录的副本作答，因此已结束会话的凭据可能在短时间内仍被接受。现在，会话检查从主导会话存储的副本读取。每次检查在该副本上进行一次小读取；无需任何配置。
- **为重新验证而使用的恢复码会被记录，在错误浏览器中被拒绝的关联会记下其账户。** 当用户在会话内再次提供密码和验证码（用于关联单点登录账户、替换恢复码或移除身份验证器）且恢复码被接受时，现在会写入一条标签为 `reauth` 的 `mfa_recovery_code_used` 审计记录，与登录时使用恢复码已有的记录（无标签）一致。当单点登录关联的返回到达并非发起它的浏览器时写入的 `sso_refused` 记录，现在会记下该关联所属的账户。在已升级的 Pod 上，在错误浏览器中到达的关联返回，无论送达哪个地址，都不会再消耗该关联；无法从数据库读取其连接的回调会以 503 响应，并保留登录或关联以便重试，而不是将其作为无效状态消耗掉。
- **重新关联单点登录账户不再恢复因解除关联而结束的会话。** 解除某人与身份提供方的关联，一直会结束通过该关联进行的登录。此前，如果在同一连接上再次关联此人（无论是同一外部账户还是另一个），解除关联之前的登录会话在其令牌尚未过期时仍可刷新，并再次被视为有效会话。现在，单点登录会话与其所使用的具体关联绑定，因此解除关联后，此人必须通过新的关联重新登录。升级前建立的登录会话同样会因重新关联而结束。所有 Pod 都升级完成后还会出现另外两个效果。单点登录在更新此人的受管成员关系期间，如果其关联被移除，或其连接被删除或变得不可用，会被以需要关联或连接不可用为由拒绝，正在更新的租户的成员关系更改会回滚，但已更新的其他租户会保留更改；待连接恢复可用后，此人重新登录即可。此外，已结束的登录会话不能再确认第二因素注册；此人需要先重新登录。
- **租户事件用量现在以一致的快照读取。** 用量总数与标记某一天已完成的标志现在一起读取，因此与当天最后一次按小时汇总同时发生的请求，不会再显示标记为已完成的旧总数。无需更改任何设置，升级时也无需任何操作。

### v1.14.0 — 批量变更证据经过签名供审计人员离线核验，仪表板可以通过链接共享 {#v1140-upgrade}

#### 升级到 v1.14.0 前 {#v1140-before-upgrade}

- **签名的批量变更证据需要暂存磁盘和已初始化的签发者。** 证据路由和基于磁盘的暂存卷默认安装，但在实例运维人员初始化证据签发者之前，所有下载都会被拒绝；该调用是使用身份令牌的 API，`dcctl` 只能通过 HTTPS 访问。首次使用之前，请确认集群能为 device-management 的 Pod 提供该磁盘：chart 只在 device-management 中挂载一个 `320Mi` 的 emptyDir（根文件系统仍为只读），`functionalAreas.device-management.evidenceSpoolMiB` 可在 288 至 65,536 MiB 之间设置其大小。288 MiB 的最小值可容纳两个 128 MiB 的下载，并为文件系统开销预留 32 MiB。`dcctl bootstrap --values` 和 `dcctl upgrade --values` 都接受该键。然后初始化签发者，把 `device:read` 和 `fleet:export-evidence` 授予需要的成员，并把信任文档和签发者 ID 交给审计人员。
- **device-management 和 event-management 现在始终监听 TCP 8082 端口。** 该端口用于仪表板分享链接，只要部署了这些服务就会开放，无论分享链接是否启用。它们的 Service 新增了对应的 `internal-share` 端口。启用 `networkPolicy.enabled` 时，chart 仅允许实例命名空间内的 Pod 访问该端口，但 `extraPorts` 中针对 TCP 8082 的条目会向所有来源开放，请检查是否存在此类条目。如果您使用自己的网络策略、服务网格或端口清单，请在启用分享链接之前，允许 dashboard-management 访问这两个服务的 8082 端口；阻止该访问的策略会导致分享链接失败。
- **分享链接读取端口仅限实例命名空间访问。** 启用 `networkPolicy.enabled` 时，chart 现在还会为
  device-management 和 event-management 生成 NetworkPolicy，仅允许实例命名空间内的 Pod 访问其分享链接
  读取端口（8082），与 user-management 内部端口的现有做法一致。它们的公共端口、运维端口和
  `extraPorts` 端口保持原样开放；针对 TCP 8082 的自定义 `extraPorts` 条目会允许任何来源访问该端口。
- **在升级之后为指定租户开启仪表板分享链接。** 分享链接默认关闭。仅在升级到 v1.14 已在所有 Pod 上完成之后
  再开启，不要在同一次升级中开启，因为 v1.13 的 dashboard-management Pod 重新保存仪表板受众时可能悄悄使其
  链接失效。然后为指定租户启用：使用 `dcctl` 时，在传给 `dcctl upgrade --values` 的文件中将
  `functionalAreas.dashboard-management.shareLinks.tenants` 设为租户令牌的 YAML 列表；直接使用 Helm 时，
  设置同一个值，或继续在 `functionalAreas.dashboard-management.extraEnv` 中设置
  `DC_DASHBOARD_SHARE_LINK_TENANTS`（以逗号分隔的租户令牌列表），两者同时设置时以后者为准。使用
  `dcctl upgrade` 时，`--values` 会替换实例上已记录的覆盖文件，因此请在所传文件中包含所有要保留的现有调优
  值。启用分享还需要受信任的代理，并会涉及 device-management 和 event-management 的 TCP 8082 端口；请参见
  关于这两者的单独说明。恢复备份后，在重新开放链接之前，将 `DC_DASHBOARD_SHARE_LINK_EPOCH` 设为新值
  （例如 `2`），以终止备份中存在的所有链接。使用 Helm 时通过
  `functionalAreas.dashboard-management.extraEnv` 设置；`dcctl --values` 覆盖文件不接受 `extraEnv`。
- **dashboard-management 现在挂载实例根密钥。** 它从根密钥派生分享链接的签名密钥，因此与其他使用该密钥的区域一样，无论分享链接是否开启，其 Pod 都会挂载专用的 `dci-<id>-root-key` Secret 和完整的 `instance` 文档。如果您维护着可读取根密钥的工作负载清单，请将 dashboard-management 加入其中。如果您自行管理 `dci-<id>-config`，请保留其 `instance` 条目，dashboard-management 现在会读取它。
- **仪表板公开分享链接需要配置受信任的代理。** 当 `DC_DASHBOARD_SHARE_LINK_TENANTS`
  列出任何租户时，如果未设置 `infrastructure.http.trustedProxies`，dashboard-management
  将拒绝启动，因为否则公开查看器在每个副本上按来源计算的请求配额会以入口代理的地址为键，通过同一代理到达的所有查看者会共用一份配额。该列表必须覆盖入口控制器以及其前面
  转发客户端地址的任何代理。`dcctl` 优先使用显式给出的 `--trusted-proxies`，并在之后的升级中保留该列表；
  否则根据集群的 Pod 网段设置，无法读取时回退到实例已记录的列表，若也没有，则需要提供
  `--trusted-proxies`。直接使用 Helm 时，请在启用分享链接之前将
  `instance.config.infrastructure.http.trustedProxies` 设置为入口控制器的 CIDR 范围。未启用分享链接的实例不受影响。
- **dcctl 拒绝含义不明确的实例配置文档。** `dcctl bootstrap` 和 `dcctl upgrade` 现在会在更改实例配置之前，逐个键读取实例配置 Secret 的 `instance` 条目（以及存在时的 `instance-runtime` 条目）；当任一条目在同一对象内重复某个键、以不止一种写法拼写 `infrastructure.messaging.failedEventReplay`（服务匹配键时不区分大小写），或为该设置赋予不是 JSON 布尔值的值时，命令会停止。值为 `true` 同样会被拒绝：本版本中失败事件重放仍然被锁定关闭。`dcctl upgrade --dry-run` 执行同样的检查。`dcctl bootstrap --dry-run` 不执行，因为它只是尽力读取已有的 Secret；正式运行的 `dcctl bootstrap` 在取得集群占用并可能已构建本地镜像之后才进行该检查，因此在那里的拒绝不会立刻出现。`dcctl backup` 执行同样的检查；HA 辅助命令直接解码 `instance` 条目，不执行此检查。dcctl 写入的文档从不会出现这些情况，只有手工编辑或外部提供的 Secret 才可能出现。请删除重复的键或多余的写法，删除非布尔值的重放设置或将其设为 JSON 的 `false`，然后重新运行命令。

#### v1.14.0 新增内容 {#v1140-whats-new}

- **`dcctl backup` 可以挺过集群代理上的消费者领导者选举。** 在集群代理上，代理导出一个流时会向该流的每个消费者询问其状态；如果某个消费者在两秒内没有可达的领导者（例如在代理 Pod 滚动重启期间其领导者正在重新选举），代理就会放弃。此前 `dcctl backup` 会直接失败并报告 `snapshot status: 500 failed to get consumer state`。现在它会在最多十秒内重新请求，且仅在该流的归档尚未写入任何内容时才会这样做。同样的重试也适用于集群代理的 `stream assignment not present in clustered mode` 拒绝，已恢复的流在其分配尚未挂接的短暂时间内可能给出该拒绝。任何其他拒绝，或在已写入归档字节之后才出现的拒绝，仍会使备份失败，并且已经开始的快照尝试可能运行超过十秒。
- **`dcctl bulk-change evidence` 用于导出和验证签名证据（Preview）。** `export TOKEN --out FILE --tenant TENANT` 通过 HTTPS 下载（拒绝明文 HTTP；请传入 `--tls`，或使用 `--instance` 从实例的声明中获取该设置）一次批量变更的签名证据，只有当文件完整到达、并且写明了你的租户和该变更时，才会写入 `--out`。`verify FILE --trust TRUST.json --issuer ID --tenant ID [--change TOKEN]` 只读取本地文件，离线检查文件，并且只有在全部检查通过之后才打印它所验证的内容。对于实例运维人员，`initialize` 创建证据签发者，`trust --out FILE` 写出要交给审计人员的公开信任文档；两者都使用身份令牌登录，不选择租户，并且同样要求 HTTPS。参见[签名证据](../guides/bulk-changes.md#signed-evidence)。
- **证据下载拒绝带请求体的请求，并在发送前再次检查授权。** 对 `/api/device-management/bulk-change-evidence` 发出的声明了请求体的 `GET` 会以 HTTP 400 被拒绝，在 HTTP/1 上还会关闭连接。`dcctl` 和普通 HTTP 客户端不会发送请求体，不受影响。在文件准备期间失去 `device:read` 或 `fleet:export-evidence` 授权的成员，现在会收到 `forbidden`，而不是文件。格式错误的变更令牌会在任何成员资格检查之前被拒绝；副本已能看出会因繁忙而拒绝的下载（该租户在此副本上已有下载正在进行，或此副本上已有两个下载正在进行）同样如此。这一提前检查不预留任何名额：通过它的下载，如果在此期间名额被其他下载占用，仍可能在成员资格检查之后因繁忙被拒绝。每个租户的成员资格检查在每个 device-management 副本上同时最多进行两个。`dcctl bulk-change evidence verify` 也会拒绝签名时间早于捕获时间的文件。
- **可以下载已签名的批量变更证据（Preview）。** 拥有整个租户成员资格并持有 `device:read` 和 `fleet:export-evidence` 的人员，可以把一次批量变更的证据下载为一个已签名的文件，供审计人员离线验证。device-management 上的 `bulkChangeEvidenceExport(token)` 查询会检查调用者的资格和该变更的证据状态。令牌未指向你租户中的任何批量变更时返回 null；变更无法导出时，`ready` 为 false，`code` 说明原因，且没有下载路径；否则返回其下载路径 `/api/device-management/bulk-change-evidence?token=…`。其 `ready` 标志仅供参考，因为下载时会另外检查签发者是否已初始化、暂存磁盘是否可用且不繁忙。文件取自数据库的同一个一致视图，在发送第一个字节之前就已完整签名并暂存，因此中断的下载永远不会看起来是完整的。代理、服务和有范围限制的成员会被拒绝；令牌签发后被撤销授权的成员同样会被拒绝。`fleet:export-evidence` 已在上一版本中预留，现在开始检查。持有全部权限（`*`）的角色（例如内置的租户管理员）已经拥有它；请把它授予其他需要的人员。
- **证据签发者归实例运维人员所有。** device-management 现在在 `/api/device-management/admin/graphql` 提供一个仅接受身份令牌的管理 API。`initializeBulkChangeEvidenceIssuer`（需要 `settings:write`）创建实例的证据签发者及其签名密钥；在它运行之前，所有下载都会被拒绝。`bulkChangeEvidenceTrust`（需要 `settings:read`）返回签发者 ID 以及验证者用来核对文件的公开信任文档。请通过你自己的渠道把这两者交给审计人员，并在任何密钥变更或恢复之后重新获取信任文档。`@devicechain/client` 在 `AREAS` 中加入了 `device-management/admin`，并使用身份令牌调用它。
- **仪表板公开分享链接（Preview）。** 租户管理员可以向任何人提供一个只读链接，无需登录即可
  查看某个仪表板的一个已发布版本，显示该仪表板已共享给的某一个客户的设备读数。链接通过 GraphQL API
  创建、列出和撤销（控制台尚未显示分享链接），并在浏览器中通过 `/dash/share.html` 打开；参见公开仪表板
  查看器的说明。链接只显示该版本明确指定的设备和测量值的最新值及有限历史（最近一小时、六小时或一天），
  并且只显示大约从该客户拥有每台设备之时起的数据：截止点是设备当前所有权的起始时间加上实例的
  `maxEventFutureSkewSeconds` 容许值，因此时钟偏快的设备在转移之后补传的积压数据仍可能出现，调低该设置
  会使截止点提前。链接最长七天后过期（默认一天）。在被撤销、仪表板被删除或不再共享给该客户、以及创建者
  失去所需权限之后，链接会在下一次请求时被拒绝。使用告警、命令、地图、表格、分组、关系或没有固定设备的
  插槽的版本会被拒绝。GraphQL 操作为 `createDashboardShareLink`、`dashboardShareLinks`、
  `revokeDashboardShareLink` 和 `revokeDashboardShareLinks`；需要不受范围限制的成员同时持有
  `dashboard:write` 和 `member:write`。凭据只返回一次，并且只以带密钥的摘要形式存储；查看者以 bearer
  令牌的方式携带它调用 `POST /api/dashboard-management/public/graphql`。分享链接**默认关闭**；如何开启请
  参见“升级前”部分。
- **用尽配额的分享链接会返回 HTTP 429。** 公开查看器端点会限制每个链接的请求配额，以及所有链接合计同时处理的
  请求数量。超过任一限制的请求都会被拒绝，返回状态 `429` 和 `request limit exceeded`，收到该响应的客户端
  应等待后再重试。
- **公开仪表板查看器（预览）。** 持有分享链接的任何人现在都可以在浏览器中打开已发布的仪表板，
  无需登录。通过仪表板 API 创建链接，然后将实例地址加上 `/dash/share.html#` 和链接凭据发给接收者。
  该页面为只读，不能嵌入其他网站，并会在读取凭据后将其从地址栏中移除，因此重新加载页面需要使用原始链接。
  **刷新**会读取最新数值并再次检查链接：已撤销或已过期的链接会显示为不可用。链接始终显示创建时对应的版本，
  因此重新发布后若要停止分享某个小组件，请撤销该链接。
- **device-state 在关闭时可以干净地停止。** 如果在不活动扫描仍在运行时开始关闭，已排队的扫描可能在关闭信号之后启动。现在不活动监控会先检查是否正在关闭，不再开始新的扫描。
- **文档版本历史。** 版本菜单显示近期版本和下一版本。已归档版本（不再出现在菜单中）的链接会打开最新版本中的对应页面。如果该页面已移除，则会打开相应语言的文档首页。
- **MQTT 捕获丢失告警允许个别读数落在界限内。** 对于已稳定的事件，如果在覆盖至少 10 秒的窗口内，最新一次读取和至少三分之二的读取显示缺口超过恢复阶段的上界与容差之和，该事件现在会以原因 `deficit_grew` 记录，并计入 `MqttCaptureGapUnestimated`（原因记录在事件指标上，告警读取的是汇总计数器）。落在界限内的读取会使该事件在该次采样时无法被确认，同一事件仍可能在之后的读取中满足条件；回落的缺口仍由估算涵盖。
- **固定的基础镜像和集群内 MinIO 默认镜像已更新为较新的构建。** DeviceChain 服务镜像（使用 `ko` 构建的镜像；前端镜像有自己的基础镜像）的基础镜像，以及用于备份的集群内对象存储的默认镜像，都按摘要固定，现在两者都指向较新的上游构建。集群的对象存储会在 v1.14.0 的 `dcctl install` 应用集群先决组件时采用新镜像，而升级本来就要求在 `dcctl upgrade` 之前运行该命令；集群根不提供覆盖该镜像的选项。
- **在命令被声明期间过期的保持仍会记录为拒绝。** 如果匹配的控制保持裁决在设备声明命令之后、写入日志之前过期，`SHADOW` 日志现在会将该次声明记录为 `WOULD_REFUSE` / `CONTROL_HOLD`。
- **在仍然有效的保持下由设备拉取的命令，即使其他控制证据发生变化，也会记录为拒绝。** 此前，当设备在保持有效期间拉取命令、而命令投递在该次声明期间收到了更新的控制证据时，这次派发有时会被记录为 `WOULD_DEFER` / `FLOOR_STALE`。现在，只要命令投递已持有的证据仍能证明声明时刻保持有效，就会记录为 `WOULD_REFUSE` / `CONTROL_HOLD`。该回退仅适用于控制证据的修订在声明期间发生变化的情况；没有保持的声明，或证据已过时的声明，仍记录为 `WOULD_DEFER` / `FLOOR_STALE`，其他情况可能记录为 `FLOOR_UNINITIALIZED` 或 `VERDICT_EXPIRED`，或采用当前决定。不会额外读取证据。
- **每个租户最多同时进行两次令牌检查。** 在解析事件之前，device-management 会确认发送设备仍持有其令牌。
  过去每个 pod 对每个租户同一时间最多只执行一次这样的数据库读取，因此在负载下，繁忙租户的事件会排队等待该读取。
  现在每个 pod 对每个租户最多同时执行两次，且所有租户的读取总数受其解析器数量和数据库连接池余量的限制。
  保证不变：每次检查都由在该检查发起之后才开始的读取来回答，
  因此来自已删除或已更换令牌的设备的事件仍会被拒绝，而失败或超时的读取永远不会确认令牌。无需修改任何设置。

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

## 较早版本 {#older-releases}

新增次版本发布线时，最早一条完整记录的发布线会以简短条目移到此处。在网站仍发布该版本期间，每个条目链接到该版本文档中的完整说明（保持其发布时的内容）；网站保留最近的四个版本，指向更早版本的链接会改为打开本页中该版本的条目。每个条目还链接到其 GitHub 发布页面。所有版本都列在 [GitHub Releases](https://github.com/devicechain-io/devicechain/releases) 上。

### v1.12.0 — 已发布的意图在影子模式下评估，设备状态写入在持续负载下更稳定 {#v1120-upgrade}

<ReleaseNoteAnchor id="v1120-before-upgrade" /><ReleaseNoteAnchor id="v1120-whats-new" />

完整说明：[v1.12 文档](/1.12/deployment/releases-and-upgrades#v1120-upgrade)。GitHub 发布：[v1.12.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.12.0)。

### v1.11.0 — 可以声明并预览意图，控制保持会记录其将拒绝的操作 {#v1110-upgrade}

<ReleaseNoteAnchor id="v1110-before-upgrade" /><ReleaseNoteAnchor id="v1110-whats-new" />

完整说明：[v1.11 文档](/1.11/deployment/releases-and-upgrades#v1110-upgrade)。GitHub 发布：[v1.11.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.11.0)。

### v1.10.0 — 设备可接受批量变更，指标可携带文本，安装可以引导完成 {#v1100-upgrade}

<ReleaseNoteAnchor id="v1101-upgrade" /><ReleaseNoteAnchor id="v1101-before-upgrade" /><ReleaseNoteAnchor id="v1101-whats-new" /><ReleaseNoteAnchor id="v1100-before-upgrade" /><ReleaseNoteAnchor id="v1100-whats-new" /><ReleaseNoteAnchor id="v1100-install-terminal-ui" />

完整说明：[v1.10 文档](/1.10/deployment/releases-and-upgrades#v1100-upgrade)。GitHub 发布：[v1.10.1](https://github.com/devicechain-io/devicechain/releases/tag/v1.10.1), [v1.10.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.10.0)。

### v1.9.0 — 更新按批次推出，工具会先检查实例所提供的能力 {#v190-upgrade}

<ReleaseNoteAnchor id="v190-before-upgrade" /><ReleaseNoteAnchor id="v190-whats-new" />

完整说明：[v1.9 文档](/1.9/deployment/releases-and-upgrades#v190-upgrade)。GitHub 发布：[v1.9.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.9.0)。

### v1.8.0 — 维护窗口暂存告警通知，投递可安然度过中断 {#v180-upgrade}

<ReleaseNoteAnchor id="v180-before-upgrade" /><ReleaseNoteAnchor id="v180-whats-new" />

完整说明：[v1.8 文档](/1.8/deployment/releases-and-upgrades#v180-upgrade)。GitHub 发布：[v1.8.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.8.0)。

### v1.7.0 — 删除会传达到每个服务，会话可安然度过中断 {#v170-upgrade}

<ReleaseNoteAnchor id="v171-upgrade" /><ReleaseNoteAnchor id="v171-before-upgrade" /><ReleaseNoteAnchor id="v171-whats-new" /><ReleaseNoteAnchor id="v171-rollout-identity" /><ReleaseNoteAnchor id="v170-before-upgrade" /><ReleaseNoteAnchor id="v170-whats-new" /><ReleaseNoteAnchor id="v170-deletion-announcements" /><ReleaseNoteAnchor id="v170-deleted-anchor-shares" /><ReleaseNoteAnchor id="v170-deleted-device-alarms" /><ReleaseNoteAnchor id="v170-deleted-device-commands" /><ReleaseNoteAnchor id="v170-deleted-device-state" /><ReleaseNoteAnchor id="v170-deleted-device-updates" /><ReleaseNoteAnchor id="v170-deleted-entity-anchors" /><ReleaseNoteAnchor id="v170-shard-groups" />

完整说明：[v1.7 文档](/1.7/deployment/releases-and-upgrades#v170-upgrade)。GitHub 发布：[v1.7.1](https://github.com/devicechain-io/devicechain/releases/tag/v1.7.1), [v1.7.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.7.0)。

### v1.6.0 — 更严格的权限检查，代理重载时设备保持连接 {#v160-upgrade}

<ReleaseNoteAnchor id="v160-before-upgrade" /><ReleaseNoteAnchor id="v160-values-commands" /><ReleaseNoteAnchor id="v160-broker-reload" /><ReleaseNoteAnchor id="v160-detection-stream-location" /><ReleaseNoteAnchor id="v160-solar-campaign-position" /><ReleaseNoteAnchor id="v160-action-authorities" /><ReleaseNoteAnchor id="v160-rule-ceiling" /><ReleaseNoteAnchor id="v160-review-deleters" /><ReleaseNoteAnchor id="v160-no-escalation" /><ReleaseNoteAnchor id="v160-device-relationship-refused" /><ReleaseNoteAnchor id="v160-new-relationship-event" /><ReleaseNoteAnchor id="v160-device-uplink-guessing" /><ReleaseNoteAnchor id="v160-http-credentials" /><ReleaseNoteAnchor id="v160-credential-resupply" /><ReleaseNoteAnchor id="v160-signing-key-follow" /><ReleaseNoteAnchor id="v160-nginx-snippets-off" /><ReleaseNoteAnchor id="v160-ops-port" /><ReleaseNoteAnchor id="v160-destroy-instance-name" /><ReleaseNoteAnchor id="v160-mcp-memory" /><ReleaseNoteAnchor id="v160-mcp-discovery" /><ReleaseNoteAnchor id="v160-api-checks" /><ReleaseNoteAnchor id="v160-command-holds" /><ReleaseNoteAnchor id="v160-campaign-planning" /><ReleaseNoteAnchor id="v160-tenant-fairness" /><ReleaseNoteAnchor id="v160-escalation-clock" /><ReleaseNoteAnchor id="v160-sparkplug-limits" /><ReleaseNoteAnchor id="v160-entity-attributes" /><ReleaseNoteAnchor id="v160-nats-shard-groups" /><ReleaseNoteAnchor id="v160-backup" /><ReleaseNoteAnchor id="v160-console-dashboards" /><ReleaseNoteAnchor id="v160-console-tab-session" /><ReleaseNoteAnchor id="v160-authoring-tools" /><ReleaseNoteAnchor id="v160-npm-deprecations" /><ReleaseNoteAnchor id="v160-decoder-redelivery-budget" /><ReleaseNoteAnchor id="v160-invalid-failures-name-the-device" /><ReleaseNoteAnchor id="v160-agent-metrics" /><ReleaseNoteAnchor id="v160-other-changes" /><ReleaseNoteAnchor id="v160-going-back" />

完整说明：[v1.6 文档](/1.6/deployment/releases-and-upgrades#v160-upgrade)。GitHub 发布：[v1.6.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.6.0)。

### v1.5.0 — 自动化变更先评审，代理审批绑定登录会话 {#v150-upgrade}

<ReleaseNoteAnchor id="v150-before-you-upgrade" /><ReleaseNoteAnchor id="v150-dcctl" /><ReleaseNoteAnchor id="v150-configuration" /><ReleaseNoteAnchor id="v150-input-limits" /><ReleaseNoteAnchor id="v150-tightenings" /><ReleaseNoteAnchor id="v150-automation-review" /><ReleaseNoteAnchor id="v150-agent-actions" /><ReleaseNoteAnchor id="v150-lorawan" /><ReleaseNoteAnchor id="v150-observability" /><ReleaseNoteAnchor id="v150-concurrent-edits" /><ReleaseNoteAnchor id="v150-other-changes" /><ReleaseNoteAnchor id="v150-going-back" /><ReleaseNoteAnchor id="v150-known-issues" />

完整说明：[v1.5 文档](/1.5/deployment/releases-and-upgrades#v150-upgrade)。GitHub 发布：[v1.5.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.5.0)。

### v1.4.0 — LoRaWAN 确认下行、通过 MQTT 发送设备自有载荷，以及标明设备的通知 {#v140-upgrade}

完整说明：[v1.4 文档](/1.4/deployment/releases-and-upgrades#v140-upgrade)。GitHub 发布：[v1.4.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.4.0)。

### v1.3.0 — 命令可送达 HTTP 和 LoRaWAN 设备，投递留下凭据 {#v130-upgrade}

<ReleaseNoteAnchor id="v130-token-audience" />

完整说明：[v1.3 文档](/1.3/deployment/releases-and-upgrades#v130-upgrade)。GitHub 发布：[v1.3.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.3.0)。

### v1.2.0 — 租户自行编写的载荷解码器，以及会结束会话的证书吊销 {#v120-upgrade}

完整说明：[v1.2 文档](/1.2/deployment/releases-and-upgrades#v120-upgrade)。GitHub 发布：[v1.2.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.2.0)。

### v1.1.0 — 摄取每个事件更省 CPU，集群外的设备可通过 MQTT 接入 {#v110-upgrade}

<ReleaseNoteAnchor id="v110-ingest" />

完整说明：[v1.1 文档](/1.1/deployment/releases-and-upgrades#v110-upgrade)。GitHub 发布：[v1.1.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.1.0)。

### v1.0.0 — 首个稳定版本，数据库故障时事件被保留，Traefik 成为默认入口 {#v100-upgrade}

完整说明：[v1.0 文档](/1.0/deployment/releases-and-upgrades#v100-upgrade)。GitHub 发布：[v1.0.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.0.0)。

<ReleaseNoteAnchor id="v0270-upgrade" /><ReleaseNoteAnchor id="v0260-upgrade" /><ReleaseNoteAnchor id="v0252-upgrade" /><ReleaseNoteAnchor id="v0251-upgrade" /><ReleaseNoteAnchor id="v0250-upgrade" /><ReleaseNoteAnchor id="v0240-upgrade" /><ReleaseNoteAnchor id="v0230-upgrade" /><ReleaseNoteAnchor id="v0220-upgrade" /><ReleaseNoteAnchor id="v0220-packages" /><ReleaseNoteAnchor id="v0211-upgrade" /><ReleaseNoteAnchor id="v0210-upgrade" /><ReleaseNoteAnchor id="v0200-upgrade" /><ReleaseNoteAnchor id="v0190-upgrade" /><ReleaseNoteAnchor id="v0180-upgrade" /><ReleaseNoteAnchor id="v0170-upgrade" /><ReleaseNoteAnchor id="v0160-upgrade" /><ReleaseNoteAnchor id="v0150-upgrade" /><ReleaseNoteAnchor id="v0120-upgrade" />

`v1.0.0` 之前的版本不在此列出。其说明见 [GitHub Releases](https://github.com/devicechain-io/devicechain/releases)，以及仓库中各版本的标签。

## 数据持久性 {#data-durability}

数据库层刻意与应用**生命周期独立**。两个数据库作为带销毁保护的独立基础设施提供，因此升级、重新安装或卸载*应用*从不触及数据库。这是常见情况，也是安全的。

:::caution 从基础设施配置移除数据库是另一种操作
保护规则只在数据库*位于*基础设施配置时保护它。一旦从配置中*移除*便不再保护：移除的资源不再受配置声明规则覆盖，移除计划会成功。数据库集群还拥有自己的卷，因此移除数据库会带走数据，而不会留下未挂接的卷。

不要通过编辑基础设施配置移除数据库来替换它。

升级在数据库迁移到 Operator 之前创建的实例，是会遇到此问题的情况，计划阶段会拒绝而不冒险。先导出两个数据库，再用 `--allow-legacy-db-removal` 重新运行 `dcctl install` 处理关系数据库，并带此参数 bootstrap 处理事件存储——此参数只是声明你已处理数据，不验证任何内容。对于本地实例，重建更简单，并刻意丢弃数据：销毁实例、重建集群、再 install 和 bootstrap，见 [v0.16.0 及更早构建的实例](#pre-declaration-recreate)。
:::

这是运行卷的持久性，不能替代生产基础设施提供的计划备份和时间点恢复。参见[部署与 Operator](./kubernetes-operator.md)，了解基础设施层与应用层如何分离。
