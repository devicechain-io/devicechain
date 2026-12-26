---
sidebar_position: 4
title: 发布与升级
---

# 发布与升级 {#releases--upgrades}

按照[安装指南](./bootstrap.md)，使用 `dcctl install` 准备集群，再用 `dcctl bootstrap`
创建实例。[终端安装器](./install-terminal-ui.md)会引导你完成相同的步骤。要将实例更新到新版本，请参阅[滚动升级](#rolling-upgrades)。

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

- **[v2.0](#v200-upgrade)**: [v2.0.0](#v200-upgrade)
- **[v1.18](#v1180-upgrade)**: [v1.18.0](#v1180-upgrade)
- **[v1.17](#v1170-upgrade)**: [v1.17.0](#v1170-upgrade)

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

在[发布页面](https://github.com/devicechain-io/devicechain/releases)下载所需版本的 `dcctl`。
在两条命令中使用同一版本标签。以下示例创建本地实例。

```bash
dcctl install local --compact --version <version>
dcctl bootstrap local devicechain --host localhost --no-tls --version <version>
```

`dcctl` 安装的 chart 也作为 OCI 制品发布。chart 标签省略发布和镜像标签开头的 `v`。
[Artifact Hub](https://artifacthub.io/packages/helm/devicechain/devicechain)列出了已发布的 chart 版本、默认取值和模板。

## 升级现有的 Helm 安装 {#chart-only-upgrade}

此流程仅适用于已直接使用 Helm 安装的实例，且仅用于在 v1 版本之间升级。创建新实例请遵循 [dcctl 安装指南](./bootstrap.md)。

`dcctl upgrade` 需要由 `dcctl` 写入的实例声明和配置。对于现有的 Helm 安装，请保留其 Helm release 和取值。

**请使用 `dcctl` 从 v1.18 升级到 v2.0。** 直接通过 Helm 安装的实例没有受支持的 v2.0 就地升级方式。请勿对其运行升级到 v2.0 的 `helm upgrade`：它既不会先停止 v1.18 服务，也不会创建新的数据库登录账号。

运行 `helm upgrade` 前，请检查滚动更新所需的 PostgreSQL 连接预算。从 v1.16 开始，
每个 AI 推理或出站连接器 Pod 都需要为每个 PostgreSQL 分片组的用量回执额外计入一个连接。
将这些连接加到所有可能同时运行的 Pod 的业务连接池容量中，包括滚动更新期间并行运行的新旧 Pod。
开始升级前，请确认登录角色的连接上限和服务器的 `max_connections` 都能容纳这一峰值。

如果现有的 `full` release 没有足够的连接预算来启用 `automation`，请在沿用的取值中清空 `profile`，并提供一份不含 `automation` 的显式 `enabledFunctionalAreas` 列表。

请使用目标版本的 chart。示例使用 `default` 命名空间中的 release `dc`。请替换为现有 Helm release 的名称和 release 所在的命名空间。

```bash
helm get values dc -n default -o yaml > dc-values.yaml

helm upgrade dc deploy/helm/devicechain \
  -n default \
  -f dc-values.yaml \
  --set image.tag=<new-version>

rm dc-values.yaml   # 此文件包含实例机密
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
现在必须满足五项条件。任何一项不满足，`helm upgrade` **在渲染时失败**，不会继续。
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
- **必须设置 `instance.existingRootKeySecret`**：设为 `dci-<instance.id>-root-key`，即实例命名空间中的
  Secret，其 `rootKey` 条目保存实例原始的 base64 256 位密钥。同一把原始密钥还须保留在
  `dci-<instance.id>-config` Secret 的 `instance` 条目中；两者不一致或缺少任何一个，渲染都会被拒绝。
  升级时切勿更换密钥。

每个 `helm` 错误都会指出所需值和原因。
chart 正常写文档时的两项转换，即 `infrastructure.shutdown` 块，以及未部署 AI 功能区时移除
`infrastructure.aiInference`，仍像以前一样由你自行复现。
:::

<a id="zero-downtime-upgrades"></a>

:::caution 仅用 chart 安装的实例还需注意两点
- **使用 `instance.existingSecret` 时，请自行创建所需的 `instance.configMountSecret` 副本。** chart 不会代为准备它，而 `dcctl upgrade` 也不适用于仅用 chart 安装的实例。除非你已创建名为 `dci-<instance.id>-config-mount-` 加 16 位小写十六进制字符的带版本副本，否则请将该值留空。
- **升级前，请从 `extraEnv` 中移除 `DC_POD_UID` 以及 event-management 的 `DC_REPLAY_WRITER_ROLLOUT`。** chart 会自行设置这两个变量；若发布配置设置了其中任何一个，渲染将失败并指出该条目。
:::

## 滚动升级 {#rolling-upgrades}

升级需要执行**两个命令**。第一个用于集群，第二个用于集群中的每个实例。
如果逐个更新 Pod，拥有多个副本的功能区可以继续提供服务。
通知管理服务会先停止所有旧 Pod，再启动新 Pod。即使有多个副本，通知投递和通知 API 也会在这段时间暂停。

下文记录另外五种例外：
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

在已有集群上，`dcctl install` 和常规（非试运行）的 `dcctl upgrade` 会检查实时的 Instance CRD 以及安装者的权限。在 install 把现有 CRD 的存储版本从 `v1beta1` 切换到 `v1` 之前，它要求提供针对该 CRD 的 UID、经过验证的控制平面快照回执。如果规划之后声明中的镜像仓库、镜像版本、配置档或额外功能区发生变化，请检查这一变更，并基于当前声明重新运行升级。

:::note 已测量的内容
升级曾在本地集群上手动演练：一个以 `--ha` 安装的实例在 MQTT 流量持续运行时被原地升级（四台设备以 QoS 1 发布，合计每秒 20 条消息，`infrastructure.nats.mqttFailClosed` 保持默认的关闭状态），其代理滚动两次，设备在每次滚动后重新连接。在一次演练中，代理已确认的每条消息之后仍被保存（11,009 条中的 11,009 条）。在另一次演练中，11,262 条已确认消息中丢失了 11 条，全部发生在某台代理服务器重启、MQTT 捕获流更换主节点期间。`mqttFailClosed` 关闭时，无论流量大小，每次代理滚动都应预期出现一个类似的短暂丢失窗口；见 [MQTT：平台代理](../reference/transport-matrix.md#mqtt--the-platform-broker)。这些演练是手动进行的。作为发布关卡的自动升级检查在没有流量的情况下运行。

尚未在生产规模的集群上、持续生产负载下测量过升级，因此 DeviceChain 不承诺不中断的升级。只有一个副本的功能区和通知管理服务在更新时会短暂中断。每台代理服务器重启时也会短暂中断。未使用 `--ha` 时，唯一的代理服务器会重启，期间代理不可用。在断开连接期间发送数据的设备必须重试。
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

显式的 `--version` 在 `dcctl upgrade` 和 `dcctl install` 中都受同一规则约束，两个方向都是如此。**早于**当前 `dcctl` 的发布会被拒绝，因为它的 chart 和基础设施配置属于它自己的发布，会围绕从未见过这些配置的镜像来规划；要回退，在该发布的说明允许时，请使用旧发布的 `dcctl`。**晚于**当前 `dcctl` 的发布同样会被拒绝，用当前 `dcctl` 去安装也无济于事：安装记录记录的是执行安装的 `dcctl`，而不是传入的 `--version`。请获取新发布的 `dcctl`，用它运行 `dcctl install`，然后再升级。`--version` 等于当前 `dcctl` 的发布和来自你自己的镜像仓库（`--registry`）的标签不受影响。不带 `--version` 的升级在实例声明的发布晚于当前 `dcctl` 时会被拒绝；从 v1.16 起，如果升级会把实例已固定的发行镜像替换为标签，也会被拒绝（参见 [v1.16.0](#v1160-before-upgrade)）。这两项拒绝都没有跳过选项。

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
  它们先停止所有旧 Pod，再启动新 Pod，滚动有意存在短暂间隙；chart 拒绝 `Recreate` 配合多副本。从 v1.17 起，`notification-management` 无论副本数多少也始终使用 `Recreate`，因此更换期间告警通知会暂停。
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

### v2.0.0 — 批量变更支持固件、更安全的硬件更换与可分享的仪表板 {#v200-upgrade}

#### 升级到 v2.0.0 前 {#v200-before-upgrade}

- **从 v1.18 升级到 v2.0 是一次计划内停机：整个实例都会停止。** `dcctl upgrade` 会显示计划并请你确认。在脚本中请使用 `--accept-major-pause`。随后它会停止该实例的所有服务，将数据库迁移到 v2.0，并启动 v2.0 服务。完成之前，API 和控制台不可用。所需时间取决于数据库的大小。之后 v2 内的升级仍为滚动升级。请按以下顺序操作：
  1. **在仍运行 v1.18 时，完成本节中的准备工作**：Instance 存储、Gateway、OAuth 作用域、`read committed`、硬件更换、固件发布，以及未完成的命令和活动周期。
  2. **备份两个数据库**（关系型存储和事件存储），并确认备份可以恢复。请将根密钥托管文件和 values 文件与备份一起保存。没有它们就无法回到 v1.18。参见[灾难恢复](./disaster-recovery.md#two-tiers)。
  3. **使用 v2.0 的 `dcctl` 运行 `dcctl install`**，每个集群一次。
  4. **对每个实例运行 `dcctl upgrade <provider> <instance>`。** 可先加上 `--dry-run` 查看计划，此时不会做任何更改。
- **停机期间发送的遥测数据可能不会被存储。** HTTP、LoRaWAN、LwM2M、Sparkplug 和外部 MQTT 消息不会被接收。设备的 MQTT 消息仅保留在消息代理容量有限的缓冲区中。如果缓冲区已满或消息代理更换领导者，即使是已确认的消息也可能丢失，设备也可能无法连接。请选择业务较少的时段，并尽可能让设备在升级后重新发送数据。
- **清除会阻止停机开始的因素。** 如果发现实例命名空间中有你自己的工作负载、有你自己的数据库会话、有已暂停的 Deployment，或 values 中的副本数为 `0`，升级会拒绝执行，并让实例保持在 v1.18。
- **如果升级中断，请使用相同的选项再次运行同一命令。** 如果中断发生在数据库迁移开始之前，dcctl 会继续升级或将实例恢复到 v1.18。在此之后只会继续升级。如果之前的运行仍占用集群，或留下了未完成的 Helm 修订版本，dcctl 会显示需要先运行的命令。
- **请使用 `dcctl` 从 v1.18 升级到 v2.0。** 直接通过 Helm 安装的实例没有受支持的 v2.0 就地升级方式。请勿对其运行升级到 v2.0 的 `helm upgrade`：它既不会先停止 v1.18 服务，也不会创建新的数据库登录账号。
- **将所有实例升级到 v1.18.0，并准备 Instance 存储。** 运行 v2.0 的 `dcctl install` 之前，集群中每个已声明的实例都必须运行正式发布的 v1.18.0，且部署已完成。版本更旧的实例需先升级到 v1.18.0。
  - 如果 Instance CRD 仍使用 `v1beta1` 作为存储版本，请由快照负责人验证可从集群外的 Kubernetes 控制平面快照恢复。在运行 v1.18 的 `dcctl install` 将存储切换到 `v1` 之前，在 Operator 命名空间的 `dc-instance-storage-snapshot` ConfigMap 中记录该快照。将快照引用填入 `snapshotRef`，将 `crdUID` 设为当前 Instance CRD 的 UID，并设置 `restoreVerified=true`。
  - CRD 切换到 `v1` 后，运行 `dcctl instances rewrite-storage --kube-context <context>` 重写已存储的对象。如果重写尚未完成，请重新运行该命令。如果命令报告 `[v1]` 但缺少有效的重写证明，请按提示将 `v1beta1` 恢复到 `status.storedVersions`，然后重试。确认存储版本为 `v1`，且 `status.storedVersions` 仅列出 `v1`。v2.0 还会检查重写已完成，或存在从一开始就使用 `v1` 存储的记录。
  - 在 Instance 清单中使用 `apiVersion: core.devicechain.io/v1`。从 v2.0 起，版本策略涵盖 Instance `v1`。Kubernetes 在整个 v2.x 系列中仍提供 `v1beta1`，并返回弃用警告。
  - 完成下文的 Gateway 切换和 OAuth 步骤，并等待所有服务完成 v1.18 滚动部署。使用 `dcctl` 升级时，v1.18.0 镜像必须是正式发布的镜像，并按摘要固定。请使用与你所用的 v2.0 `dcctl` 构建版本对应的发布镜像。v2.0 安装会检查所有已声明实例的运行版本和 OAuth 规则的强制执行状态。
  - 运行 `dcctl install` 或 `dcctl upgrade` 的 Kubernetes 身份需要对 `nodes` 具有集群级 `get` 权限。命令会读取相关 Pod 所在的节点，并根据镜像索引中该节点平台对应的信息验证正在运行的镜像摘要。
  - 运行 v2.0 的 `dcctl install` 前，请协调处理缺少现行 Instance 声明的 DeviceChain Helm 发行实例。任何发行实例缺少声明都会导致安装停止。
  - 完成下文的准备工作后，先运行 v2.0 的 `dcctl install`，再对每个由 `dcctl` 管理的实例运行 `dcctl upgrade`。请完成升级后再启用或停用功能领域。如果升级停滞，请按[恢复未完成升级的流程](#v1170-before-upgrade)继续升级。
  - 为实例添加 device-state 时，请在本次升级的 values 文件中设置 `functionalAreas.device-state.config.projection.deviceAffinity: 'off'`。启用亲和性时，如果缺少 device-state 的 Deployment，升级会拒绝添加该功能领域。
  - 如果为 MQTT 5 预览版维护自定义 NATS 权限，请在升级前更新权限。允许 MQTT 5 监听器向 `$DC.<instanceId>.mqtt5-policy.v1` 发布消息，并允许 device-management 订阅该主题。如果旧的共享登录账号仍存在，请禁止该账号在此主题上发布和订阅。`dcctl` 会更新其管理的消息代理上的这些权限。
  - 如果升级报告缺少 MQTT 5 预览版的登录 Secret，请从备份恢复后重试。如果首次启用在写入这些 Secret 前中断，请先恢复启用前的消息代理配置，再重试。
- **按安装方式选择操作步骤。** 创建新实例时，请使用 `dcctl install` 和 `dcctl bootstrap`，也可以使用这两个命令提供的[终端安装界面](./install-terminal-ui.md)。直接通过 Helm 安装的实例没有受支持的 v2.0 就地升级方式。参见[升级现有的 Helm 安装](#chart-only-upgrade)。
- **使用 v1.18 的 `dcctl` 将流量切换到 Gateway。** 对于由 `dcctl` 管理且仍使用 Ingress 路由的实例，请按照 [Gateway 切换指南](./ingress-cutover.md)操作。
  1. 运行 `dcctl install <provider>` 准备集群，再对每个受影响的实例运行 `dcctl upgrade <provider> <instance> --ingress-controller auto`。在此步骤更改 Gateway 类或主机名。在 values 文件中设置 `ingress.gateway.className`，修改 Instance 的 `spec.host` 更改 HTTP 主机名，或用 `--mqtt-host` 更改 MQTT 主机名。
  2. 等待 Gateway 报告 `Programmed`，且 GatewayClass 和路由报告 `Accepted`。验证通过 Gateway 的 TLS 和流量，再按需切换 DNS。如果本地集群的旧控制器占用 80 和 443 端口，请使用 `dcctl install` 打印的 Traefik `kubectl port-forward` 命令。
  3. 流量切换后，在 v1.18 上运行 `dcctl upgrade <provider> <instance> --drop-legacy-ingress`。运行前，请用 `kubectl -n dci-<instance> get gateway devicechain` 确认 Gateway 为 `Programmed`。运行 `kubectl -n dci-<instance> get httproute -o yaml`，检查实例每条路由的 `status.parents`。其中 `devicechain` Gateway 对应条目的条件必须为 `Accepted=True`，且该条件的 `observedGeneration` 必须与路由的 `metadata.generation` 一致。如果 Gateway 使用 HTTPS，v1.18.0 的命令会检查证书的就绪状态和签发方。如果使用 v2.0 移除路由，命令还要求 Gateway 为 `Programmed`、GatewayClass 为 `Accepted`，且已部署 Chart 中的 HTTPRoute 均由该 Gateway 标记为 `Accepted`。用户提供的 HTTPS Secret 缺失或不完整时，v2.0 命令会拒绝执行。如果 DNS 仍指向旧控制器或无法验证，命令会发出警告。
  4. 切换完成后，运行 `dcctl install <provider> --remove-legacy-ingress` 移除由 `dcctl` 管理的旧控制器。也可以在 v2.0 上执行。如果 `dcctl` 管理旧控制器但无法验证其 Helm 发行实例，则安装停止。单独管理的旧控制器会保留。使用单独的 OpenTofu 状态时，请参阅 [Gateway 切换指南](./ingress-cutover.md) 核实控制器的归属。
- **如果你自己运行 ingress-nginx，且使用上游的发行名称（`ingress-nginx`）。** `dcctl` 根据自己的状态判断归属，绝不会接管或移除并非由它安装的控制器。你有三种选择：
  1. 最稳妥：先在 v1.18 上完成向 Gateway 的切换。实例由 Gateway 提供服务后，v2.0 的 `dcctl install` 和 `dcctl upgrade` 不会改动你的控制器，`--remove-legacy-ingress` 也不会找到需要移除的内容。在本地集群上，你的控制器仍占用 80 和 443 端口，请通过 Traefik 的 NodePort 或 `kubectl port-forward` 访问 Traefik。
  2. 如果在运行 v1.18.0 `dcctl install` 之前集群上已有该控制器，普通的 `dcctl install` 会以 `cannot re-use a name that is still in use` 失败，并使集群处于部分安装状态；此后 `dcctl upgrade` 和 `bootstrap` 都会拒绝执行，直到安装完成。请改为运行 `dcctl install <provider> --remove-legacy-ingress`。它不会改动你的控制器。只要还有任何 Ingress 使用 `nginx` 类，它就会拒绝执行且不做任何更改，其中包括你自己应用的 Ingress，以及仍由 Ingress 对象提供服务的实例。
  3. 否则，请在 v1.18 步骤之前卸载你的控制器，让 `dcctl` 安装并记录自己的控制器。这会中断该控制器所服务的全部主机，请安排维护窗口。
- **v2.0 的 Gateway 检查和设置。** v2.0 Chart 不再生成 Ingress 对象。升级或同步时清理这些对象可能移除仍在承载流量的路由。如果某实例仍有归属于它的 Ingress 却没有可用的 Gateway，`dcctl install` 的初步检查会在更新 Operator、CRD 或安装记录之前停止。存在可用的 Gateway 即可通过此项初步检查。请在升级前完成上述流量检查和切换。使用 `kubectl -n dci-<instance> get ingress` 列出实例的实时 Ingress。
  - 只有 Chart 能列出旧 Ingress，且对象带有发行实例注解或使用 v1.18 的名称，同时 `ingress.removeLegacyRoutes` 未设置或为 false 时，Chart 才能检测到旧 Ingress。离线渲染和客户端试运行会跳过实时检查。`dcctl` 还会检查上一个 Helm 清单，并在通过移除检查后设置 `ingress.removeLegacyRoutes`。
  - `ingress.controller` 只接受 `gateway`，且 `dcctl` 拒绝 `--ingress-controller nginx`。Chart 不再接受 `ingress.className`、`ingress.annotations`、`ingress.uploadMaxBodySize` 或 `ingress.legacy`。在 `dcctl` 的 values 文件中，如果前三项已有记录，CLI 会警告并忽略这些项；新增或修改的值，以及任何 `ingress.legacy`，都会被拒绝。沿用自上一个发行实例、现已移除的设置会被丢弃。
  - `--drop-legacy-ingress` 和 `--remove-legacy-ingress` 参数以及 `dcctl install --aws-nlb nginx` 或 `all` 已弃用，在 v2.0 中仍然有效。
- **在所有现有实例仍运行 v1.18 时，启用 OAuth 作用域规则的强制执行。**
  - 先更新 OAuth 客户端。从 v1.2 开始，在 `client_credentials` 请求中指定 `resource` 却省略 `scope` 或留空的用法已弃用。v2.0 的 `/oauth/token` 会拒绝此类请求并返回 `invalid_scope`。请明确指定作用域，例如 `read-only`。如果客户端需要未绑定资源的写入令牌，则省略 `resource`。
  - 在升级时沿用的 values 中，将 `functionalAreas.user-management.unscopedClientCredentials` 设置为 `enforce`。
  - 如果实例通过 dcctl 安装，请使用 v1.18 的 `dcctl upgrade` 应用这些值。等待所有 user-management 副本启用规则并完成滚动部署，再运行 v2.0 的 `dcctl install`。该命令会检查每个已声明实例的 v1.18 工作负载。
  - 在 v2.0 中，`observe` 会在启动时记录警告，作用域规则仍会强制执行。
  - 查询 `devicechain_usermanagement_oauth_unscoped_client_credentials_total` 时，将 `verdict="would_reject"` 改为 `verdict="rejected"`。
- **请在升级前完成硬件更换。** 在仍运行 v1.18 时，保存新设备的凭据并确认它可以连接。升级会禁用 `replaceDevice`，升级完成后，在开启写入者普查之前，v2.0 会拒绝更换。**如果你在 v1.18 上更换过设备，并希望继续这样做，请开启普查**，方法见下文“请准备写入者普查”。**在 v1.18 上更换过的设备无法在 v2.0 上再次更换**：请将其新硬件注册为新设备。
- **请在升级前完成或中止固件发布。** v2.0 不会更新 v1.18 的发布尚未到达的设备，该发布会一直处于打开状态。请将其中止，并在升级后启动新的发布。
- **请在升级前让 HTTP 拉取设备的命令执行完毕。** 对于 v1.18 为使用 HTTP 拉取通道的设备排队的命令，v2.0 不会下发，也不接受设备对其的确认或响应。请先让设备取走并答复这些命令，或在升级后重新发送未完成的命令。MQTT 设备不受影响。
- **请在升级前让活动的周期执行完毕。** 活动最多提前 36 小时规划每个周期。对于 v1.18 已规划的周期，v2.0 会跳过其中尚未发送命令的每台设备，原因为 `DEVICE_REPLACED`。如果该周期必须执行，请在升级后删除该活动并重新创建。
- **升级后，重试覆盖的设备会减少。** 重试命令批次或活动周期时，不包含首次被拒绝的设备，也不包含升级前已发送的批次或周期中的设备。请向这些设备发送新命令。
- **如果升级停在更换禁用机制这一步，** 请排除原因后再次运行 `dcctl upgrade`。日志会指出失败的步骤。
  - **锁或连接超时：** 另一个会话持有迁移所需的锁，或数据库没有空闲连接。如果数据库报告了表名，错误信息会指出该表。请终止阻塞的会话。
  - **禁用机制未生效：** 它缺失、已关闭或被改动，例如在手动修改或恢复之后。请使用 Secret `dci-<instance>-rdb-dm-serve` 中的登录账号登录关系型数据库。如果只是被关闭，请执行 `ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement;`。如果其触发器或函数缺失或被改动，请执行 `DELETE FROM "device-management".device_management_migrations WHERE id = '20270412000033';`，并确认其报告恰好删除了一行。下次运行升级时会重新安装该机制。
- **写入 PostgreSQL 时使用 `read committed` 隔离级别。** 使用默认设置的 PostgreSQL 安装无需更改。在任何更严格的隔离级别下，数据库会拒绝修改设备的 `SHARED` 属性，也会拒绝修改租户的分区或固定设置。
  - 升级前，请使用实例的登录账号在实例数据库中执行 `SHOW default_transaction_isolation;`。如果返回其他值，请将服务器、数据库或登录账号中的覆盖设置重置为 `read committed`，并重启 PgBouncer 等外部连接池，让其连接使用新设置。升级后仍请保持该设置。
  - `dcctl upgrade` 会在停止服务之前检查每个写入设备属性的登录账号。如果它拒绝执行，请按照提示操作，然后重新运行。
- **删除租户后，其令牌永久停用。** 请停止重用已删除租户的令牌，并更新这样做的自动配置脚本。新令牌不能再与已删除或现有租户的令牌相同，仅大小写不同也不行。显示名称可以相同，现有租户不受影响。
  - 升级前，请将现有租户与删除历史进行对照。使用重用令牌创建的租户，仍可能受到前一个租户的延迟删除请求或消息的影响。另请检查是否有仅大小写不同的现用令牌。
  - 恢复备份后，请先核对并补齐令牌历史，再创建租户。
- **device-management 和 command-delivery 使用各自的数据库登录账号。** 在停机期间，`dcctl upgrade` 会把这两个 schema 分别移交给各自的角色，并为服务提供以该角色身份运行的登录账号：`<id>_dm-serve` 和 `<id>_cd-serve`。实例的登录账号 `<id>` 不再能读写这两个 schema，因此请修改用它读取这些数据的脚本或报表。
  - 这两个账号的连接数取自实例原有的上限。
  - 如果恢复的是此更改之前的备份，`dcctl bootstrap` 会在启动服务之前完成移交。
  - 要轮换其中某个密码，请仅删除实例命名空间中对应的 Secret，然后运行 `dcctl upgrade`。Secret 名称格式为 `dci-<instance>-rdb-<area>-<purpose>`，其中区域为 `dm` 或 `cd`，用途为 `serve`、`migrate` 或 `purge`。轮换 `serve` 密码会重启该服务的 Pod。
- **只有服务自己的数据库登录账号才能写入设备属性、命令以及相关的控制记录。** PostgreSQL 会拒绝任何其他登录账号（包括超级用户）的写入，并报告错误 `writer below control protocol floor`。如果你有直接写入这些表的脚本，请改用 API。
- **为新增的少量连接预留余量。** 租户删除现在使用专用的数据库登录账号 `<id>_tenant-purge`，每个实例需要在关系型存储上多占用 4 个连接。`dcctl upgrade` 会创建该账号及其 Secret `dci-<id>-rdb-tenant-purge`；如果存储没有足够的余量，它会在做出任何更改之前拒绝执行。没有该账号，user-management 不会启动：如果 Secret 被删除，请运行 `dcctl upgrade` 重新创建。如果你限制了 NATS 连接数，请为 `command-delivery`、`device-management` 和 `update-management` 的每个 Pod 各多留一个连接。
- **安装了 update-management 时，device-management 会在升级结束时再重启一次。** dcctl 会再次提交 Helm 发行实例，从而开放固件发布。在此之前固件发布不可用。如果 dcctl 在两步之间被中断，下一次 `dcctl upgrade` 会将其开放。升级还会多创建一个 Secret，即 device-management 访问 update-management 所用的凭据。
- **通过 HTTP 拉取命令的设备必须仅在确认被接受后才执行命令。** 设备原本就必须在执行命令之前先确认，现在还必须等待 `204` 应答。请求超时，或收到 `429` 或 `5xx` 时，必须重新发送确认。收到 `401` 时，必须先更新凭据。收到 `403`、`404` 或 `409` 时，必须停止并丢弃该命令。请检查不读取应答就执行命令的设备固件。C# SDK 本来就会对除 `204` 之外的任何应答引发异常。参见 [HTTP 命令拉取](../concepts/commands.md#http-command-pull)。
- **升级前请检查 LoRaWAN 下行 Webhook。** 检查每个连接器的草稿和最新发布的版本。从 `headers` 和 `authHeader` 中移除所有以 `X-DC-` 开头或名为 `Proxy-Authorization` 的请求头（不区分大小写）。对于 `authHeader`，请使用默认的 `Authorization` 或网络服务器接受的其他请求头。重新输入 API 令牌，保存并发布连接器。v2.0 会将受影响的命令标记为 `UNSENT`，并在死信中记录原因。要查看它们，请运行 `dcctl dead-letters list` 并加上 `--kind command --source outbound-connectors`。
- **今后每次升级之前，请将强制执行控制保持的租户返回 `SHADOW`。** 这与从 v1.18 升级无关，因为在 v1.18 上没有租户可以强制执行。在 v2.0（包括候选版本）上使用[强制执行](../guides/enforcing-control-holds.md#upgrade)之后，则需要这样做：让每个租户返回，等到返回为 `COMPLETE`，再升级，等待滚动更新完成，然后重新请求强制执行。如果另一个版本的 Pod 启动时租户仍在强制执行，该租户会以 `RECOVERY_REQUIRED` 停止；在你让它返回 `SHADOW` 之前，平台既不接受也不发送它的命令。
- **从你自行管理的实例配置 Secret 中移除重复的 JSON 成员。** Helm 现在会拒绝该 Secret 及其挂载副本中的重复成员。请在升级前删除重复项，并保留当前生效的配置。使用 `instance.existingSecret` 时，请将 `instance.existingSecretChecksum` 设为更新后的 `instance-runtime` 文档的 SHA-256 摘要。使用 `instance.configMountSecret` 时，请创建一个包含两个已清理条目的新版本副本，并将该值指向它。将现有根密钥保留在专用 Secret 和 `instance` 条目中，并从 `instance-runtime` 中移除。
- **移除现在由 Chart 设置的变量。** Chart 会为命令投递服务设置 `DC_POD_NAME`、`DC_NODE_NAME` 和 `DC_COMMAND_RELEASE`。`functionalAreas.command-delivery.extraEnv` 中使用这些名称的条目会被忽略，可以删除。
- **Widget SDK 导入。** 在 v2.0 中，请将以下名称的导入来源从 `@devicechain/widgets` 改为 `@devicechain/widget-sdk`：`pickSample`, `optBoolean`, `WidgetProps`, `WidgetComponent`, `WidgetFrame`, `WidgetSubjectProvider`, `WidgetSelectProvider`, `useWidgetSelect`, `WidgetTimeZoneProvider`, `useWidgetTimeZone`, `WidgetThemeRootProvider`, `useWidgetThemeRoot`, `WidgetCandidatesProvider`, `useWidgetCandidates`, `useFlashOnChange`, `flashTextStyle`, `flashBackgroundStyle`, `FlashValue`, `fitValueFont`, `useMeasurementStream`, `useAlarmStream`, `useCommandStream`, `useLocationStream`, `useDatasourceAvailability`, `useDashboardHub`, `useHubConnectionState`, `HubConnectionBadge`, `useResolvedBindings`, `useViewerBindings`, `useSlotCandidates`, `useCandidates`, `css`, `FlashDirection`, `WidgetFrameProps`, `WidgetSelect`, `WidgetCandidates`, `MeasurementStreamState`, `AlarmStreamState`, `CommandStreamState`, `LocationStreamState`, `CandidatesState`, `DatasourceAvailability`, `HubConnectionBadgeProps`, `ThemeVar`。
- **ECharts 导入。** 请将以下名称的导入来源从 `@devicechain/widgets` 改为 `@devicechain/widget-sdk/echarts`：`EChart`, `buildLineOption`, `buildGaugeOption`, `resolveChartTheme`, `useChartTheme`, `EChartOption`, `LineChartOptions`, `GaugeChartOptions`, `ChartTheme`。
- **其他组件导入。** 请使用 `@devicechain/widgets` 的 `BuiltinOptionIssue` 替换 `OptionIssue`。将 `WIDGET_CHANNEL[id]` 替换为 `builtinWidgetDescriptors[id].channel`，将 `WIDGET_BINDS_DATASOURCE[id]` 替换为 `builtinWidgetDescriptors[id].datasource.mode !== 'none'`。请使用 `@devicechain/dashboards` 的 `isTerminalCommandStatus` 替换 `isTerminalStatus`。
- **TypeScript 穷举分支。** 如果代码对 `@devicechain/dashboards` 的 `DatasourceSelector['kind']` 或 `DatasourceSelectorKind` 使用穷举 switch，请添加 `case 'fleet'`。对 `WidgetType` 使用穷举 switch 时，也请处理 `fleet-total`。
- **如果你要更换设备，或打算强制执行控制保持，请准备写入者普查。** 两者都需要它，而它默认关闭。请在 `dcctl upgrade` 使用的 `--values` 文件中设置 `claimReadinessCensus.enabled: true` 来开启它。该文件会替换为该实例记录的值，因此请在其中保留你的其他设置。如果是为了更换设备，可以随时开启，对已有的租户同样有效。如果是为了强制执行控制保持，请在创建以后需要强制执行的租户之前开启。
  - 它需要 Kubernetes 1.30 或更高版本，以及由 `dcctl` 安装的正式发布镜像。运行 `dcctl` 的账号必须能够管理 `kube-node-lease` 中的 Role 和 RoleBinding，读取实例命名空间中的 `dc-<instance.id>-owner-tls` Secret，并创建用于 TokenReview 的 ClusterRole 和 ClusterRoleBinding。
  - 不要在 `extraEnv` 中设置 `DC_OWNER_DM_ACCOUNT`、`DC_OWNER_CD_ACCOUNT` 和 `DC_OWNER_POD_NAME`。如果由 Chart 创建共享服务账号，请将 `serviceAccount.name` 设为不同于专用服务账号的名称。Chart 会拒绝这些冲突配置。
  - 再次关闭普查时，请在升级命令中省略 `--skip-infrastructure`，以便撤销额外的权限。
- **如果你在 v1.18 上启用了可选的舰队提供方。** 它是通过 Helm 安装的，因此请[使用 `helm upgrade` 和提供方的值文件](https://docs.devicechain.io/zh-CN/deployment/fleet-manager#rerun)升级。`dcctl fleet-manager install` 会拒绝启用了 `provider.enabled` 的发行实例，`dcctl fleet-manager provider upgrade` 只处理由 dcctl 安装的提供方。升级前请先完成以下操作：
  - 新建一个数据库 Secret，包含 `ca.crt` 和使用 `sslmode=verify-full` 且主机名与服务器证书匹配的 `dsn`。将 `provider.databaseSecretName` 指向该 Secret，并保留旧 Secret 直到部署完成。
  - 如果值文件包含 `provider.console`，请确保其每个 Secret 的名称不与其他提供方 Secret 或镜像拉取 Secret 重复（默认名称为 `fleet-standing`、`fleet-console-trust` 和 `fleet-browser`）。否则升级会失败并提示 `providerIdentity requires dedicated Secret names`。
  - 防止接管密钥进入 PostgreSQL 日志。为舰队运行时登录账号将 `log_parameter_max_length` 和 `log_parameter_max_length_on_error` 设为 `0`，将 `debug_print_parse`、`debug_print_rewritten` 和 `debug_print_plan` 设为 `off`。如果已加载 `auto_explain`，请将 `auto_explain.log_min_duration` 设为 `-1`。关闭参数审计，并避免提供方和 dcctl 经过会记录 SQL 的代理。这些设置在下次登录时生效，因此请在升级前重新连接 v1.18 的连接池并用 `SHOW` 检查。如果无法检查，请暂停接管。升级后请继续保留这些设置。
- **运行 `dcctl install` 的脚本。** 传入 `--ui=plain`，即使在交互式终端中也会保留纯文本输出和提示。使用 v2.0 的默认设置时，如果没有连接终端或有输入输出流被重定向，命令仍会使用纯文本模式。
- **.NET 和 Unity SDK：早于约一年的读数。** 当 `occurredTime` 早于当前时间超过 365 天 23 小时时，`EmitMeasurementsAsync` 和 `EmitLocationAsync` 现在会在发送之前抛出 `ArgumentOutOfRangeException`。平台会拒绝超过 366 天的读数。此前，MQTT 可能会确认这类读数，而平台随后将其丢弃。如果应用会上传旧读数，请在更新 SDK 之前处理该异常。
- **如果设备会上报 eSIM 清单，请做好准备。** DeviceChain 现在可以记录设备的 eSIM：其 EID 和配置文件。上报只会记录清单，绝不会切换配置文件。
  1. 如果 PostgreSQL 记录语句或对语句进行日志采样，请为 device-management 的数据库登录账号设置 `log_parameter_max_length = 0`。否则，按精确标识符搜索和写入清单可能会被拒绝。
  2. 升级后，请为需要查看完整 EID 和 ICCID 或按标识符精确筛选的角色授予 `device:esim:identifiers:read`。其他人只能看到末四位。
  3. 允许设备通过 MQTT 发布 `esim.inventory`。升级之前上报过的清单必须重新上报。拥有整个租户的 `device:write` 和 `device:esim:identifiers:read` 权限的操作员可用 `seedDeviceEsim` 录入设备清单；如果设备已上报，该操作会返回 `false`。
- **升级前已更换硬件的 eSIM 上报。** 升级后，请重新连接新设备并重新上报其 eSIM 清单。如果保存了最近一次更换的 `replacement.id`，请在上报主题末尾加上 `~{replacementId}`，即可立即识别新设备。使用常规主题时，请以 QoS 0 或 1 发布，并从更换时间与旧硬件最后一个凭据被停用、删除或转移的时间中取较晚者，等待超过 13 小时。因此被拒绝的上报计入 `replaced_unit`，并发送到该设备的死信流。
- **升级后请重新发布未处理的意图草稿。** 仅当你打算使用意图晋升审核（预览）时才需要这样做。在 v1.18 上发布的版本没有作者记录，因此请先做一次新的修改并发布，再申请审核。请向决定租户是否使用审核的自定义角色授予 `intent:actuation-policy` 权限。
- **图表设置无法在公开视图中显示时，会拒绝创建新的公开链接。** v1.18 会接受这类图表，但公开视图会忽略这些设置，只绘制各时间桶的平均值。v2.0 会指出相关图表并拒绝创建链接。如需分享图表，请使用折线图，关闭时段比较，按测量项分组，选择平均值，并将时间桶宽度设为自动。先发布仪表板，再创建链接。包含设备群汇总的仪表板无法分享。
- **升级后，请重新加载所有打开的仪表板编辑器。** 浏览器中仍打开的 v1.18 编辑器会在保存时丢弃新的**场景轮播**和**立体**设置。它会拒绝打开使用详情状态、设备清单或下载视图上下文的仪表板。

#### v2.0.0 新增内容 {#v200-whats-new}

- **以下接口在 v2.0 退出预览。** [版本策略](./versioning-policy.md)现在涵盖它们：
  - **命令和审批：** 会话内 `stepUp`，以及命令和批次的 `originClass` 证据。
  - **备份：** 流和对象备份，包括验证和恢复规划。
  - **设备：** X.509 就地续期，以及配置文件能力发现和编写，含照明词汇。
  - **AI 代理：** MCP 技能名称、资源 URI 和提示名称，以及读取意图计划、详情、版本历史、影子报告、配置计数和事件的 MCP 工具。
  - **意图、保持和用量：** 自动化区域的按需启用入口和 `automationInfo`；用于观察、预览、起草和发布意图以及读取影子评估结果的 GraphQL 操作；用于记录控制保持并查看它会拒绝哪些操作的 GraphQL 操作；以及两项管理用量查询，它们按日报告整数下限。
  - **`dcctl` 命令：** `setup` 和 `doctor` 及其退出码、`rollout-fence status`、`intent` 的读取和生命周期命令（包括 `preview`）、用于导出每日事件用量的 `usage export`，以及仅用于观察的 `fleet-manager install` 和 `uninstall`，连同 `FleetManager` 记录和观察器的 chart 配置值。
  - **控制台：** 德语。
- **仍处于预览阶段：** 控制保持的强制执行、待处理的保持、意图晋升审核、意图激活、`rollout-fence` 的写入操作、可选的舰队提供方，以及 `dcctl usage export --include-admissions`。
- **使用 `dcctl` 安装 DeviceChain。** 按照[安装指南](./bootstrap.md)，使用 `dcctl install` 准备集群，再用 `dcctl bootstrap` 创建实例。这两个命令都提供[终端安装界面](./install-terminal-ui.md)。v2.0 中，`dcctl install` 在交互终端中默认打开此界面。在 CI、重定向流或使用 `--yes`、`--dev` 或 `--dry-run` 时会使用纯文本输出。使用 `dcctl upgrade` 更新实例。对于已通过 Helm 安装的实例，请参阅[升级现有 Helm 安装](#chart-only-upgrade)。
- **控制保持可以拒绝操作（预览）。** 平台运维人员可以逐个把租户从 `SHADOW` 切换到 `ENFORCE`。在该模式下，有效的保持会以 `CONTROL_HOLD` 拒绝它所覆盖的共享配置写入和命令，人员自己直接发起的操作除外。升级不会切换任何租户：在 `SHADOW` 下，保持会立即记录，不会阻止任何操作。参见[强制执行控制保持](../guides/enforcing-control-holds.md)。
  - 只有在 v2.0 上、写入者普查已开启时创建的租户才能切换。从 v1.18 升级而来的租户会一直处于 `SHADOW`。
  - 只有通过 MQTT 3.1.1 发送的命令受到覆盖，因此租户强制执行期间，HTTP 命令拉取、期望配置、MQTT 5 连接和固件更新都会关闭。
  - 管理 API 可以请求强制执行、中止请求，并在运维人员确认随之失效的保持之后让租户返回 `SHADOW`。`tenantControlAdmissionReadiness` 会指出阻止租户切换的原因。
  - 如果某个命令投递进程在发送过程中停止，所有租户的强制执行都会被阻止。`blockedCommandPublishers` 会列出这些进程。在你确认该进程已彻底停止后，`assumeCommandPublisherSends` 会记录其命令可能已送达。这些命令绝不会重新发送，并以结果未知告终。
- **更换设备硬件时，会先关闭旧设备的工作。** 在新设备接替之前，平台会关闭发给旧设备的命令和固件更新，并结束其连接。如果更换中途停止，任何有权修改设备的人都可以继续。
  - 历史记录会说明是全部工作均已关闭，还是由操作员确认了无法排除的情况。未强制执行控制保持的租户始终需要该确认。
  - 规则仍可能同时使用两台设备的读数。
  - 更换需要 update-management 和写入者普查。默认安装已包含 update-management，但普查默认关闭。缺少其中任何一项，`replaceDevice` 都会被拒绝。请参见[如何开启普查](../guides/enforcing-control-holds.md#census)，它需要 Kubernetes 1.30 或更高版本。
  - GraphQL 架构新增 `DeviceReplaceResult.sessionsEnded`。`false` 表示平台无法确认旧设备的会话已结束。结果仍会包含新设备的一次性凭据。
- **更换实体设备后重新下发命令。** 你可以在控制台的命令历史记录中或通过命令投递 API，将已结束的命令重新下发到当前在役的设备。新命令会关联原命令。如果结果未知，你必须确认原命令可能已经执行。
- **当读数未指明物理设备时，规则命令仍然有效。** 由普通 MQTT 读数、设备组，或并非由任何读数开始的静默所触发的规则仍会发送命令：发给原设备；对于替换设备，仅当规则的触发时间比替换设备接管命令下发至少晚一分钟时才发送。对于静默，以开启该静默的读数的接收时间为准，而不是规则触发的时间。更换之后，旧设备以 QoS 2 发送的读数，或被你自己的消息代理滞留的读数，仍可能为新设备触发规则。
- **可在预配配置文件中设置证书续期。** 在控制台中，拥有 `device:write` 权限的成员可以启用就地续期、设置证书过期后的续期宽限期（按小时或天），并在替换证书首次成功连接时停用旧证书。
- **在批量变更中更新固件。** 按设备列表顺序发布制品，可限制下发速率和并发数，也可在首台设备上试运行。启动前请审核封存的制品摘要和记录的签名者，并在变更详情页查看预留和尝试结果。
- **Python 设备 SDK（预览）。** 从 `sdks/python` 安装 [Python SDK](../reference/python-sdk.md)，即可通过启用 TLS 的 MQTT 连接发送事件并响应命令。需要 Python 3.10 或更高版本。设备可使用访问令牌或 X.509 证书进行身份验证。该 SDK 处于预览阶段，针对真实代理服务器的互操作性检查尚待完成。
- **仪表板公开分享链接。** 实例运维人员为租户启用后，获授权的成员可以在控制台的“共享”侧栏中为已发布的仪表板创建、复制和撤销链接。持有有效链接的任何人都可以查看该已发布版本及符合条件的设备读数，无需登录。视图为只读，即使发布了更新版本，链接仍显示所保存的版本。分享功能默认关闭，现有的租户允许列表会保留。
- **详情视图和全页仪表板。** 从仪表板打开设备详情视图，再通过面包屑返回。可在控制台中编辑和预览详情视图。公开链接可在其设备和指标范围内显示详情视图，最多 12 层。全页布局占满视口并保留仪表板外观。
- **仪表板立体外观。** 在仪表板编辑器的“看板外观”中选择“立体”，即可添加多层阴影或玻璃效果。只有当面板显示告警，或读数达到 `major` 或 `critical` 级别的阈值时，面板才会升起。对于已分享的仪表板，请创建新的公开链接以显示该外观。
- **通过 API 清除立体外观或场景轮播。** 替换草稿时必须保留 `canvas.depth` 和 `broadcast`。如需清除，请发送 `clearSettings`，指定 `CANVAS_DEPTH`、`BROADCAST` 或两者，并提供草稿当前的 `expectedUpdatedAt`。否则服务器会返回 `DASHBOARD_SETTING_CLEAR_REQUIRED`。
- **仪表板场景轮播。** 在仪表板编辑器中选择「场景轮播」，用仪表板及其组件创建定时轮播，然后在展台模式下打开已发布的仪表板。轮播可切换到轮播所用设备的新告警，随后回到原场景。屏幕会显示数据源故障，并遵循显示设备的减少动态效果设置。屏幕上的上一个、暂停和下一个按钮在几秒无操作后淡出，在有指针、触摸或按键操作，或其中一个按钮获得焦点时重新出现。
- **仪表板模板库。** 打开「仪表板 → 新建仪表板」预览八种布局，包括智能楼宇、能源、冷链、室内空气质量和运维大屏。查看每种布局所需的设备，选择模板即可创建草稿。
- **设备群汇总组件和最新读数 API。** 汇总某一测量项在设备组、设备类型或客户范围内的最新读数：总和、平均值、最小值、最大值或上报设备数。卡片涵盖查看者可访问的设备，显示计算时间以及参与计算的设备数，例如 50 台中有 48 台参与，另外两台读数已过时。公开链接无法显示设备群汇总。
  - 设备状态 API 的 `fleetLatestMeasurement` 返回同样的统计数据，需要 `state:read` 和 `device:read` 权限。如果目标包含超过 20,000 台可见设备，或单位未知或不一致，查询会被拒绝，并返回错误代码而不是部分结果。
  - 设备管理 API 的 `fleetMeasurementMembers` 会列出可见成员，需要 `device:read` 权限。请将 `cap` 设为 1 至 20,000 之间的值。如果访问权限有范围限制，请查询范围内的设备组或客户。
- **仪表板设备清单。** 在设备槽位上启用清单，即可分页浏览设备、查看资产层级，或选择静态设备组和已发布的动态设备组。选择设备后，绑定到该槽位的组件会随之更新。
- **仪表板设备群地图。** 启用后可聚合邻近的设备位置、使用键盘浏览组内设备，并识别过时的位置。可将所选地理围栏的边界添加到地图，供有权访问的查看者使用。
- **交互式平面图。** 在实时仪表板中，点击图片热点即可为关联组件选择设备或房间，或打开已发布的仪表板。热点可以显示名称和带单位的实时读数。标记按阈值区间显示颜色，屏幕阅读器可以读出区间名称。
- **时序柱状图、面积图和时段比较。** 可用柱状图或面积图显示分桶统计值，并与更早时段的同一统计值比较。图表和 CSV 会保留较早数据的原始日期。缺少数据的时间桶会标明，被窗口截断的时间桶会标记为不完整。如果窗口重叠或偏移量不是整数个时间桶，则不显示比较。分桶时间窗口和 CSV 导出现在以整分钟开始和结束。现有图表保留原有设置。公开链接仅显示折线图。
- **内置世界地图随主题切换。** 地图组件和地理围栏编辑器可在浅色和深色之间切换，保留当前视图、标记和正在绘制的围栏。配置了瓦片提供商的地图继续使用该提供商的瓦片。
- **展示墙取证。** 启用选项后，仪表板的 ZIP 下载文件包含当前选择、时间范围和更新状态。展示模式的控件在仪表板上方自动换行，轮播会在连接中断导致预加载失败后重试。
- **仪表板组件更易阅读和使用。**
  - 告警表、时间线和图表图例会在有显示名称时使用该名称，缺少名称时显示告警键。查看者可以按严重程度或状态筛选告警表中已加载的行。
  - 最新读数卡片、仪表和统计卡片可以显示当前阈值标签。统计卡片可用颜色表示数值下降是改善，例如用量减少。
  - 显示设备的符号、卡片和计数器可为仪表板上的其他组件选中该设备。SCADA 组件新增九种能源符号。
  - 时间范围、选择项和提示框现在都是 DeviceChain 自己的控件，可用键盘操作。长标签会换行、可滚动或缩短，不再被直接截断。现有仪表板无需更改。
- **仪表板命令不会重复发送。** 组件等待回复期间，发送按钮会保持禁用，并忽略双击中的第二次点击。如果回复丢失，用相同的设备、命令和负载重试会沿用提交令牌，服务器因此能够识别。自定义宿主必须转发 `@devicechain/dashboards` 中 `WidgetActions.sendCommand` 可选的第四个参数所带的 `{ token }`。
- **命令组件保留最新的实际状态。** 较早观测但较晚送达的读数不再覆盖较新的读数。
- **告警时间线和在线状态变更。** 这两个组件现在可读取某一时间范围内最多 1,000 条记录（原为 100 条），有新记录到达时仍从最后一条继续，并可在读取失败后通过仪表板的“刷新”按钮重新加载。时间线会说明它只显示每条告警的最新周期。
- **保存仪表板时保留无法识别的字段。** 只要控制台能够打开仪表板，保存或导出仪表板 JSON 时就会保留当前编辑器版本无法识别的字段和组件。导出为模板时会省略无法识别的字段、组件选项和组件。
- **eSIM 清单。** 设备的 eSIM 选项卡显示清单及其来源，获授权的操作员可在此录入。设备列表及其 CSV 导出和 GraphQL 可按清单或连接服务提供商筛选设备。同一租户中，一个 EID 或 ICCID 同一时间只属于一台设备。精确搜索所用的标识符不会进入网址，MCP 设备工具遵循调用者的标识符权限。
- **控制台首页。** 在一个页面上查看活动告警、近期断开连接的设备、批量变更、更新发布以及等待你审批的事项。显示哪些面板取决于你的权限。设备注册表为空时，首页会引导你连接第一台设备并确认数据已到达。
- **控制台首页的实时演示。** 如果租户尚无设备，可以启动包含 12 个冷库传感器的演示，在已发布的仪表板上查看温度、门状态和告警。演示在浏览器标签页中运行。重新加载后可继续演示，也可在首页移除演示资源。
- **设备概览。** 在「设备」中选择一台设备，打开「概览」即可查看连接状态、最新读数、活动告警、位置、待处理事项和近期活动。如果你有权限，可以直接在概览中确认告警。
- **从控制台顶部搜索。** 点击“搜索”或按 Ctrl+K（Mac 上按 ⌘K），即可跳转到页面，按名称或令牌查找设备、仪表板和其他资源，打开新建设备或仪表板的表单，或在浅色与深色主题之间切换。
- **按状态筛选设备列表。** 新的“状态”筛选只显示在线、离线或已断开的设备，并在整个设备群范围内给出正确的分页和总数。主页上的“在线”和“离线”总数会打开已筛选的列表。状态会替换其他列表筛选条件，不能与它们组合。在 `deviceStates` 搜索中，将可选字段 `presenceSource` 设为 `ASSERTED` 或 `INFERRED`，即可区分已上报的断开与单纯的静默。
- **在控制台发起批量变更。** 打开**批量变更 → 发起变更**，在开始前审核设备列表的共享设置变更。你可以跟踪进度和各设备的结果、暂停变更、预览恢复、中止变更，或创建需单独批准的回退变更。控制台会显示最近一次可重试的错误、等待重试的设备数量，以及下发等待的原因。GraphQL 新增 `BulkChange.lastErrorAt`、`BulkChangeLine.lastErrorAt` 和 `BulkChangeProgress.retrying`。变更类型筛选器会标记仍处于预览阶段的类型。
- **更易访问的控制台。** 你可以用键盘打开列表中的每一行，无需鼠标即可在画布中为规则连线，并可通过“跳到内容”跳过导航。对话框关闭后会把焦点还给打开它的控件。按钮、菜单和消息都具有可访问的名称，并在两种主题下加深了对比度不足的文字。
- **控制台可在手机和窄屏上使用。** 页面不再横向滚动，标题和操作按钮可以换行，宽表格支持触控和键盘滚动，触控区域更大。列表筛选和仪表板操作各集中在一个按钮中。日期和时间字段跟随控制台的主题和语言。
- **控制台中的数字字段。** 字段会保留你输入的数字，滚动页面时数值不变。以前可能在没有提示的情况下保存上一个有效数字的表单，现在会在字段包含非数字文本时禁用保存按钮，并说明原因。
- **未能加载的页面现在可以重试。** 升级替换了已打开标签页下的控制台文件，或网络中断时，未能加载的页面或面板会显示错误，其中的**重试**按钮没有任何作用。现在它会重新获取该页面，旁边还提供**重新加载**。
- **按名称显示租户。** 登录时的租户选择器、租户切换器、管理控制台、仪表板查看器和 OAuth 同意页面会同时显示租户名称和 ID，便于区分同名租户。未命名的租户显示其 ID。客户端可以在成员关系列表中请求 `tenantName`，并继续使用 ID 选择租户。
- **`dcctl` 的 `--tenant` 接受租户名称。** 精确匹配的 ID 优先。如果两个租户同名，dcctl 会列出它们的 ID。在没有终端时，更改内容的命令需要提供 ID。
- **新租户使用生成的 ID。** 控制台会生成 UUID 并提供复制按钮；省略令牌时，`createTenant` 也会生成一个。如果答复丢失，使用同一 ID 重试会确认该租户，而不会再创建一个，因此可能重试的 API 客户端应保存并发送自己的 UUID。`dcctl tenant create` 的行为相同，`--resume` 会重新发送已保存的请求。你仍可通过 API 指定 ID，现有租户保留其 ID。
- **`dcctl` 会在网络故障后重试下载 Chart。** 安装、升级或恢复时，只有报告的所有错误均为 Chart 下载网络故障时才会重试。
  - 最多尝试三次，两次重试前分别等待 5 秒和 15 秒。只有等待时间能在首次尝试开始后的十分钟内结束，才会安排重试。重新应用前，`dcctl` 会确认集群身份未改变且仍持有集群租约。重试耗尽时，错误会列出主机及尝试次数。安装中断后，重新运行同一条 `dcctl install` 命令即可继续。
- **`dcctl upgrade` 会在记录升级设置之前确认仍持有集群租约。** 如果命令读取实例声明时租约被其他进程接管，原来的升级进程会在记录目标版本和设置之前停止。
- **更安全地删除实例。** 如果 Helm 报告了发布不存在以外的卸载错误，或卸载后仍能查到发布记录，`dcctl destroy` 会停止。确认发布已不存在后，才会继续删除基础设施和数据库。
- **启动时验证数据库架构。** 如果查询超时，Pod 日志会指出是哪条查询，Kubernetes 会重启 Pod 以重试。可能的原因是锁等待或数据库繁忙。重试期间，在 PostgreSQL 的 `pg_stat_activity` 中找到等待中的会话，再用 `pg_blocking_pids(pid)` 找出阻塞它的会话。
- **告警历史记录。** 设备管理服务现在会记录告警的每个周期。对于升级之前的告警，只能恢复仍保存的最近一个周期，并会跳过触发时间与解除时间相同的已解除告警。周期会在解除 30 天后删除，可通过 `functionalAreas.device-management.config.alarmCycleRetentionDays` 更改。未解除的周期和告警本身会保留。
- **告警在各处使用相同的名称。** 告警页面、设备上的“告警”选项卡、仪表板和主页都显示告警的自定义名称和设备名称。只有在没有名称时，才显示告警键和设备令牌。GraphQL 客户端可以查询告警名称、最近一次读数的指标和单位，以及设备名称；除访问告警的权限外，还需要租户范围的 `device:read`。升级之前的告警在再次触发之前可能缺少这些详情。
- **告警通知的恢复能力更强。** 系统会先让每个目标都获得一次发送机会，再重试失败的目标，并跳过已接收通知的目标。其他调度器可以接管中断的升级级别，包括最后一级。始终未送达的目标会记录在死信中。进程崩溃仍可能导致通知重复。
- **编辑通知渠道。** 渠道的地址和凭据现在会一起保存。每次发送前，系统会读取当前的地址和凭据，并在本次发送的所有重试中沿用。如果在 v1.18 上保存渠道时失败过，请在升级后核对其地址并重新输入凭据。
- **命令在发送的那一刻会再次检查。** 如果平台等待数据库锁期间命令已过期，或其设备已被停用，该命令不再发送。传输层在执行前所做的检查现在也包括过期和设备停用。已停用设备的命令保持 `HELD`，直到设备重新启用。因过期而被拒绝的命令通常以 `EXPIRED` 结束，但如果过期清扫在拒绝被记录之前先处理了它，仍可能以 `TIMEOUT` 结束。
- **丢失的命令响应。** 将命令标记为失败之前，命令投递服务现在会核对响应是否属于同一设备和同一次下发。无法证明这一点的响应会保留在死信中供查看，命令状态保持不变。
- **命令恢复。** 只有当记录的路由和设备当前的在线状态都指向 LwM2M 时，才会在设备通过 LwM2M 唤醒时重试滞留的命令。没有路由记录的尝试会保持 `SENT` 状态，直到得到处理结果或超时。记录只表明 DeviceChain 选择了哪条路由，而不表明设备实际收到了什么。
- **活动重试会保持正确的状态。** 如果 v1.18 上的重试中断，导致部分设备仍标记为已拒绝，请再次执行重试。它会更正周期摘要，不会重复发送这些设备的命令。
- **设备更新。** 设备会在下次同步时收到错过的更新通知，已结束的更新不再遮挡其他组件仍在进行的更新。如果在打开文件期间下载授权过期或任务被取消，服务器会在发送任何数据之前拒绝下载。同一时刻开始的两次制品上传不再会被混淆。
- **意图晋升审核（预览）。** 租户可以选择启用对某个已发布意图确切版本的审核，前提是已观察其计划将执行的操作至少 24 小时。批准有效期为七天。从最后一天起可以申请续期。续期需要对仍然有效的同一计划重新进行独立投票，且不能将批准延长至首次申请后的第 90 天之后。续期待处理期间，原批准在到期前仍然可见。该预览版不支持激活意图。
- **舰队提供方控制台（预览）。** 可选的舰队提供方现在有了自己的网页控制台和登录。拥有项目授权的用户可以查看清单并接受仅用于观察的计划。接受计划只会记录一次审核，不会更改实例。登录使用 DeviceChain 账号，也可以选用外部 OpenID Connect 签发方。
  - 安装时，先[准备提供方的两个数据库](https://docs.devicechain.io/zh-CN/deployment/fleet-provider-databases)，再依次使用 `dcctl fleet-manager provider` 的 `bootstrap`、`install`、`enroll`、`finalize` 命令，最后再次运行 `install` 进行发布。`--dry-run` 可预览安装。在 dcctl 通过 HTTPS 检查完所有端点之前，控制台不会对外公开。参见[发布提供方控制台](https://docs.devicechain.io/zh-CN/deployment/fleet-manager#provider-console)。
  - `provider rotate` 可更换数据库密码、接管密钥、签名密钥或签发方信任，`--abort` 可撤销尚未切换任何凭据的轮换。请预留登录中断时间。参见[轮换凭据](https://docs.devicechain.io/zh-CN/deployment/fleet-provider-databases#rotate)。
  - `provider uninstall` 会保留观察器和数据库，因此可以重新安装控制台。`provider restore` 可恢复一对匹配的数据库备份。部分操作顺序尚不支持：恢复或重新安装之后不能升级或轮换，轮换之后不能卸载。
  - `provider upgrade` 只能修复已与 dcctl 运行同一 v2 版本的控制台。v2.0.0 没有获准升级到更高版本的路径。
  - 运行 dcctl 的身份需要对 `nodes` 具有集群级 `get` 权限。请勿对 v2.0 安装的控制台使用 v1.18 版 dcctl：它的卸载会遗留路由、数据库、密钥和 Secret。
- **舰队提供方可以接管 v1.18.0 实例（预览）。** v2.0 提供方可为运行 v1.18.0 的实例创建接管计划，并仍接受由 v1.18.0 提供方签发且尚未过期的计划。
- **舰队观察器的变更使用 dcctl 集群锁。** 安装、升级和卸载会报告当前的锁持有者。如果 Helm 发布在检查后发生变化，升级和卸载会停止。在新的管理集群中，dcctl 会创建 Operator 命名空间来保存锁。无法创建 Operator 命名空间的账户会收到警告，并在没有锁的情况下继续。
- **客户端 SDK 的会话变更和请求取消。** `@devicechain/client` 的 `RequestOptions.signal` 接受 `AbortSignal`。更换访问令牌获取函数会清除架构缓存。如果应用在用户登录、退出或切换租户时继续使用同一函数，请调用 `invalidateAuthSession()`。使用 `getAuthSessionGeneration()` 读取当前会话代数，使用 `subscribeAuthSession()` 监听变更。启用架构协商后，经过身份验证的架构探测限时 15 秒。
- **校园能源管理演示。** 运行 `dcctl sim create campus --manifest campuspulse`，然后用生成的文件启动 `dc-simulator --handshake <file>`。在 Alderbank 校园看板上，可以查看八栋楼宇的用电需求，对比前一个模拟日的逐小时用电量，并跟踪光伏发电量和电池电量。使用校园平面图、楼宇列表或告警排查泳池疑似漏水、图书馆用电需求突增或光伏逆变器跳闸。每个模拟日持续 24 分钟。
- **智能办公室演示场景。** 运行 `dcctl sim create office --manifest officepulse`，然后用生成的文件启动 `dc-simulator --handshake <file>`。模拟器会创建一栋两层的楼宇、八个上报温度、湿度、CO2 和人数的房间，以及电表和水表，并以压缩为 24 分钟的一天运行。模拟器还会发布一个仪表板，其中包括按楼层查看房间及平面图、按小时显示的用电量和用水量及其与上一周期的对比、区间说明文字，以及可筛选、可打开的告警。
- **城市空气质量演示。** 使用 `dcctl sim create airpulse --manifest airpulse` 创建模拟，然后使用命令输出的文件路径运行 `dc-simulator --handshake <file>`。在布拉肯福德空气质量仪表板上，可以查看 12 个室外监测站中哪些正在上报、哪些地点有活动告警。在分区地图或空气质量评分排名中选择站点，即可将该站点最近一个模拟日的读数与演示限值对照。每个模拟日持续 24 分钟，包含午后臭氧升高、早高峰污染加重和一个站点停止上报的情景。
- **无人机竞速模拟器。** 模拟器的 `drone-race` 清单使用随机种子运行一场可重现的八机竞速，提供三维遥测、赛门参考用时和圈速。使用 `drone-race` 握手文件时，请运行 `dc-simulator --handshake <file> --race-output <new-directory>`。输出目录必须尚不存在，用于保存 `telemetry.ndjson` 和 `truth.json`。仪表板录制会在有海拔数据时将其保留。
- **数据库或消息代理不可用时，死信不再丢失。** 投递次数耗尽的通知现在会一直等待并重试，直到死信写入成功。如果服务在最后一次投递时无法写入死信，只要原始消息仍被保留，记录器就可以在之后补写。这只恢复失败的记录，失败的操作仍需单独恢复。此类故障期间 `MaxDeliveryRecordsWaiting` 可能触发，死信写入后即恢复。
- **设备的最后一次读数不再因反复合并失败而丢失。** 以前，当某个读数的实时状态合并在每次投递尝试中都失败时，该读数会在未应用的情况下被视为已处理。现在设备状态服务会修复它，在已有更新读数时保留更新的那个，并在修复失败时重试。两个副本同时更改同一设备的状态时，落败的一方会立即重试，而不必等待重新投递。
- **事件持久化。** 事件管理服务会等待消息代理确认失败事件报告已写入，再确认对应的源消息。如果发布失败，消息代理可以在现有投递次数上限内重新投递源消息。
- **事件汇总和每日用量。** 汇总的刷新和回填使用各自的时限，会重试被中断的更改，并且不再影响其他查询的时限。每日事件用量在停机后补算时会保留当天所有小时的数据，时钟偏快也不会再导致提前结算某个小时。
- **后台任务不再因遗留的数据库锁而停滞。** 在 v1.18 中，锁操作失败后，连接池中的连接可能仍持有锁，从而延迟租户清除或属性清理。现在，任务在无法确认锁是否已获取或已释放时会丢弃该连接。`devicechain_rdb_advisory_session_cleanup_failures_total{reason}` 统计这些情况，预期为零。即使只有两个可用连接，device-management 的并发任务也不再相互阻塞。
- **单个租户的故障不再拖累其他租户。** 当某个租户的工作失败或积压时，其他租户的归属和删除更新、告警分类、提案到期和更新期限仍会继续处理。到期现在以数据库时钟为准，因此时钟偏快的副本不会使任何内容提前到期。
- **已删除的租户保持删除状态。** 删除完成后，两个数据库仍会拒绝使用已停用租户 ID 的写入。
  - 当无法核实租户状态时，事件会等待且不予确认。新告警 `EventPersistenceFenceConflict` 会通知运维人员排查。
  - 在清除期间，重新注册的 LwM2M 设备会收到 `4.03 Forbidden`。
  - 如果恢复后的数据库对某个删除的记录不一致，恢复会在启动服务之前停止。参见[恢复实例](./disaster-recovery.md#recover)。
- **将设备在线状态恢复为推断模式时会报告部分进度。** 发布失败时，GraphQL 会返回消息代理在该页确认的事件数和最后确认的游标。`dcctl` 会显示进度并提示可以安全地重新运行命令。不同的无会话在线状态声明现在使用不同的去重 ID。
- **更清晰的 NATS 登录错误。** 服务会立即报告启动时的永久故障（例如登录被拒绝），而不是等到启动期限结束，并且不会在这些消息中包含凭据。如果静态 NATS 登录账号缺少权限块，配置检查会指出该账号。请使用 `dcctl broker permissions` 生成的文档进行修正。
- **HTTP 集成凭据轮换。** 当副本发现某个凭据被拒绝时，只有使用该凭据且尚未完成的设备和解码器查询会返回 HTTP 503。请使用当前有效的凭据重试这些请求。已使用新凭据的上行消息和下行确认消息仍可正常处理。在集成被停用之前已被接受的请求仍可能完成。
- **消息代理中断。** 中断不足一小时期间，服务仍按原有方式使用重连缓冲区。主连接或身份验证连接连续断开约一小时后，服务会关闭该连接并丢弃其中尚未发送的消息，存活检查随即失败，Kubernetes 会重启 Pod。外部 MQTT 消息在本地队列中另有约一小时的等待上限，排队时间可能叠加在中断时长之上。
- **登录。** OAuth 令牌端点可在每个副本上接受刚签发的授权码；授权码存储没有响应时，会返回 `server_error` 而不是 `invalid_grant`。在接受过程中过期的邀请会被拒绝。中断的 SSO 设置不会留下不完整的连接，正在分配的默认角色也不能被删除。仪表板查看器会立即退出登录，如果服务器在五秒内未确认，会显示提示。
- **AI 提供商凭据。** 新提供商及其密钥现在会一起保存，端点和密钥也会一起读取。此前，在编辑期间生成规则草稿或测试提供商，可能会将新密钥发送到原端点。选择模型和读取密钥共用五秒的时限。如果数据库响应过慢导致超时，生成草稿或测试会失败，且不会调用提供商。
- **批量变更。** 在启动请求处理期间到期的批量变更会保持未启动状态，该请求会返回到期错误。如果你使用基于快照的预览功能，升级后约 35 秒，在确认所有 device-management Pod 都运行同一版本之后，基于快照的变更才能再次启动。在此之前，启动或恢复会返回 `BULK_CHANGES_NOT_ACTIVATED`，请重复该请求。
- **并发的设备更改会返回 `STALE_WRITE`。** 创建、编辑、迁移或删除凭据，重置预配，删除配置文件，分配网关，更改设备和设备类型，以及处理委托的告警审批时，如果另一写入正占用相同的行，这些操作现在会在短时间内重试。如果冲突持续，则返回 `STALE_WRITE`，且未写入任何数据：请重新读取后再次调用。
  - 设备持续繁忙时，使用预配密钥和密钥口令的 HTTPS 注册会返回 `503 PROVISIONING_UNAVAILABLE` 和 `Retry-After: 1`。通过 MQTT 进行的证书注册会像往常一样被拒绝连接。设备可以重新连接。
  - 中途停止的设备导入会说明已创建多少台设备。重新导入时，这些行会显示为 `EXISTS`。
- **重用令牌不再导致操作错误的记录。** 如果在请求处理期间，某条记录被删除并使用同一令牌创建了另一条记录，该请求现在不会影响新记录。
  - 较慢的类型、维护窗口、通知渠道或通知策略删除请求会返回 `false`。编辑入站集成或预配配置文件会返回 `NOT_FOUND`。
  - 重试批次或活动时，会以 `RETRY_NOT_ELIGIBLE` 拒绝被重用的设备令牌，而不会把旧命令发送给新设备。启用 `allowPartial` 时，其他设备仍会重试。
  - 事件列表、测量汇总和计算指标预览只返回同一台设备的数据。重新创建的集成不会继承帧样本，事件清理会保留属于新记录的内容。
- **列表总数与其中的行一致。** 成员、邀请和服务账号列表以及通知列表现在从同一个数据库快照读取页面及其总数。
- **同一时刻发生的更改。** 发布的设备配置文件中的指标、命令和规则来自同一时刻的草稿。新告警根据同一时点的设备归属确定哪些用户可以查看。与编辑同时发生的事件或告警会使用编辑后的设备、配置文件或范围。较早的启用事件迟到时，已禁用的设备仍保持禁用，其正在处理的报告也不再更改配置状态。
- **已删除的记录保持删除状态，不会留下失去父项的类型或配置文件。**
  - 写入所引用的类型、配置文件或其他父项如果刚刚被删除，该写入不再将其恢复，而是以“未找到”失败。如果在创建或兑现设备认领时删除该设备，仍有两种情况未覆盖：认领仍可能记录该设备，或者仍可能留下指向它的归属关联。
  - 将设备移到另一类型，或将类型或定义移到另一配置文件时，如果另一请求正在更改相同的行，会返回 `STALE_WRITE`。未写入任何内容：请重新读取后重试。
  - 正在使用的类型或配置文件无法删除。如果某个配置文件持续收到写入，删除操作会在约五秒后放弃，且不删除任何内容。
- **检查一次 v1.18 遗留的记录。** 升级后，请在每个存放 device-management 数据的数据库上运行以下查询。它只读取数据，正常情况下不返回任何行。如果结果中有预配配置文件，通过它进行的注册会以 `PROVISIONING_MISCONFIGURED` 失败。

    ```sql
    BEGIN READ ONLY;
    SET LOCAL lock_timeout = '2s';
    SET LOCAL statement_timeout = '60s';
    SELECT 'provisioning_profiles' AS tbl, c.tenant_id, c.token
      FROM "device-management".provisioning_profiles c
      LEFT JOIN "device-management".device_types p
        ON p.id = c.device_type_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'device_types', c.tenant_id, c.token
      FROM "device-management".device_types c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND c.profile_id IS NOT NULL AND p.id IS NULL
    UNION ALL
    SELECT 'command_definitions', c.tenant_id, c.token
      FROM "device-management".command_definitions c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'metric_definitions', c.tenant_id, c.token
      FROM "device-management".metric_definitions c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'detection_rules', c.tenant_id, c.token
      FROM "device-management".detection_rules c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL;
    COMMIT;
    ```

  将列出的每个预配配置文件改为现有类型，或将其删除。将每个设备类型指向现有配置文件，或清除其配置文件。删除每个定义。该查询无法发现被 v1.18 恢复的父项，因为该父项已重新存在。请再次删除此类父项。
- **控制台西班牙语和德语文本：**11 处本应显示重音字母却显示问号的标签（主要在仪表板热点设置中）已恢复正确。租户删除完成后的德语文本现在说明该租户的令牌保持停用；此前误称可以再次使用。清除开始前显示的西班牙语和德语文本也不再将其称为数据恢复。
- **控制台简体中文文本：**此前仅显示问号的 21 处标签（例如手机上的“筛选”按钮和仪表板热点设置）现在会正常显示文字。

### v1.18.0 — 通往 v2.0 的过渡版本、控制台中的批量变更与更丰富的仪表板 {#v1180-upgrade}

#### 升级到 v1.18.0 前 {#v1180-before-upgrade}

- **使用 v1.18 自带的 `dcctl` 升级。** 下载你要升级到的 v1.18 版本的 `dcctl`，用它运行 `dcctl install`，然后运行 `dcctl upgrade <provider> <instance> --version <tag>`。v1.17 的 `dcctl` 会拒绝较新的目标版本。要验证该版本，请运行同一标签中的 `hack/verify-release-signatures.sh`：v1.17 附带的脚本只检查一个 chart，而 v1.18 发布了两个。参见[验证发布版本](./verifying-releases.md)。
- **任何版本的 Helm 升级卡住时都应向前恢复。** 请关闭 `--atomic`。如果 release 一直处于待处理状态，请按 [v1.17 升级说明](#v1170-before-upgrade)中待处理 Helm release 的恢复流程操作。此流程取代 v1.16 说明中的回滚建议。
- **执行器请求现在会阻止维护操作。** 执行器仍不会执行任何操作。即使执行器未注册，遇到冲突的操作时，`dcctl destroy`、升级、功能区变更以及手动释放或回收都会停止。`dcctl install` 现在会检查整个集群是否有未完成的操作或由目标端托管的基础设施状态，因此运行前请暂停提交执行器请求。请授予运维人员列出 InstanceOperation 资源和读取 Operator 命名空间中 `dcctl-infra-custody` ConfigMap 的权限。请授予安装人员列出 InstanceOperation 资源和读取 `dc-k8s-system/dcctl-infra-custody` 的权限。若执行器 API 不可用，请授予对相应 CustomResourceDefinition 的 `get` 权限，以便 dcctl 确认该定义不存在。如果目标端托管基础设施状态，请先使用对应版本交还控制权。若 API 版本或执行器协议较新，即使处理旧请求也请使用匹配的 dcctl 版本。托管记录中含有二进制数据时，维护操作也会停止。`dcctl executor unenroll --force` 只能拒绝尚未开始的协议 1 或 2 请求。如果执行器已不存在，请按照 `dcctl executor unenroll --help` 的说明确认所有工作均已停止，再安全恢复。
- **指定 OAuth 资源时请同时指定作用域。** 从 v1.18 起，可以将 Helm 值 `functionalAreas.user-management.unscopedClientCredentials` 设为 `enforce`，拒绝指定了 `resource` 却未指定 `scope` 的 `client_credentials` 请求。可以在升级到 v1.18 时设置，也可以之后再设置。每个 user-management Pod 替换为 v1.18 Pod 后，该设置即在其上生效，因此只有当所有提供服务的 user-management 副本都启用后，拒绝才可靠。已签发的令牌在过期前一直有效。让 user-management 继续使用旧镜像或将其回滚，会恢复签发。该设置保存在集群内的实例上，因此恢复到新集群时请重新传入你的 values 文件。v2.0 计划默认采用 `enforce` 模式，请提前更新调用方。在默认的 `observe` 模式下，可通过 `devicechain_usermanagement_oauth_unscoped_client_credentials_total` 计数器跟踪此类请求的数量，并在警告日志中查找对应的 `client_id`。要恢复为不拒绝，请设置 `observe`，不要删除该值。
- **检查 `extraSecrets` 中是否有功能区的配置 Secret。** 如果你直接使用 Helm chart 并启用了 `automation` 功能区，chart 现在会拒绝名为 `dci-<instance.id>-config-automation` 或 `dci-<instance.id>-config-automation-migrate` 的 `extraSecrets` 条目。请在升级前删除该条目。如果设置了 `instance.existingSecret`，这些 Secret 由你在 chart 之外写入。如果其中某个 Secret 是你的 release 根据该条目创建的，请先对它运行 `kubectl -n dci-<instance.id> annotate secret <name> helm.sh/resource-policy=keep`。否则 Helm 会在升级时删除该 Secret，下一个 automation Pod 将无法启动。
- **尚未上报的设备的所有权。** 在设备首次上报之前到达实时设备状态的所有权变更，现在会与实时状态分开保存，直到该上报到达，因此在滚动升级期间，上一版本的 Pod 仍能正常处理首次上报。如果升级期间由上一版本的 Pod 处理了该所有权变更或设备的首次上报，该设备会先显示其上报中携带的所有者（可能是之前的所有者），直到下一次周期性对账（每十分钟一次）应用较新的所有权。在此之前，限定在之前所有者范围内的用户仍可读取该设备的实时状态和最新读数，而且对账无法撤销已经提供的读取，因此在新旧 device-state Pod 同时运行期间，请避免转移设备所有权。只有设置了 `infrastructure.serviceAuth.secret`，并配置了 device-management 和 user-management 的端点时，才会运行该对账，`dcctl` 会自动设置它们。如果你自行安装 chart，请在升级前确认已设置这些值：未设置时，device-state 会记录 `Orphan sweep disabled`，此类设备可能会一直保留之前的所有者，直到再次上报。
- **使用显式设备列表的批量变更。** 创建 `config.set` 变更时，请传入可精确表示的 `LONG` 值。过去会对该值进行舍入的新请求现在会返回 `INVALID_REQUEST`。升级前创建的批量变更仍按原记录重放。设置 `fleetSnapshotScalePreview.enabled` 后，启用预览的副本会暂停执行所有批量变更，包括显式设备列表的变更，直到其 Pod 清点允许启动快照变更。启用预览后，请检查 `bulkChangeSnapshotCapabilities.startActivated`。
- **基于快照的批量变更默认不启用分片计数器。** 在**所有 device-management 副本均运行此版本**且旧版进程均无法访问数据库之前，请勿设置 `DC_FLEET_STRIPED_ACCOUNTING`。此后，如果已启用 10 万设备快照预览功能，可将该变量设为 `true`。Pod 清点结果稳定后，新建的快照计划将使用分片计数器。每次新建快照计划时都会再次检查正在运行的 Pod，只要其中有其他版本，就会拒绝该计划，且不会创建任何内容。该检查无法发现在其之后才启动的旧版 Pod，也无法发现在集群之外运行的旧版进程，而旧版进程读取分片操作时得到的计数为零。一旦启用过该选项，切勿再让旧版本连接此数据库。即使稍后关闭该选项，已有操作也会保留原来的计数器。显式设备列表始终使用原有的计数器。
- **舰队提供方（计划随 v2.0 预览版提供）。** 部署 v2.0 预览版提供方时，应用舰队数据库迁移并更新提供方的数据库权限，然后为每个项目配置一个纳管密钥。等所有正在处理请求的提供方 Pod 都使用新镜像并获得密钥后，再启用 PostgreSQL 行级安全。如果你为 Helm Chart 预先创建的 PostgreSQL 登录角色仅有 SELECT 权限，请在升级提供方前运行舰队数据库迁移，并按照 Chart 的 README 授予权限：该角色需要这些权限才能签发和接受仅观察模式的纳管回执。请参阅[舰队 Helm Chart 安装说明](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api)。

#### v1.18.0 新增内容 {#v1180-whats-new}

- **为升级到 v2.0 做准备。** 在 v1.18 中，如果实例仍在使用 ingress-nginx、user-management 观测到指定了资源但未指定作用域的 `client_credentials` 请求，或无法确认 Instance 存储已迁移到 v1，`dcctl upgrade`（包括使用 `--dry-run` 时）会发出警告。请在升级到 v2.0 之前按提示操作。这些警告不会阻止升级。
- **更安全地重试 `dcctl install` 和 `dcctl upgrade`。** 如果 DeviceChain 的 Helm release 处于待处理状态，安装会停止并说明如何向前恢复。升级会在获得集群锁后再次检查，然后才写入本地基础设施文件。试运行会在临时目录中生成计划。如果规划失败，提示会指出哪些文件可能已更改，并说明是否已删除保存的计划。
- **中断的 `dcctl upgrade` 会保留你指定的设置。** `dcctl upgrade` 现在通过一次写入，在实例上同时记录版本、`--values` 覆盖值、`--dev-allow-egress` 和 `--ingress-controller`。以前，如果运行在这些写入之间中断，可能只记录了新版本而没有记录新设置，此后不带选项重新运行时会部署旧设置。
- **安装检查不再卡住。** 如果 Docker 或 Kubernetes 集群停止响应，`dcctl install` 会指出哪项检查超时，继续完成其余检查并显示汇总结果。使用 `--dry-run` 时也是如此。在 Windows 和 macOS 上，如果主机卷在查询可用磁盘空间时停止响应，安装预检会发出警告并继续执行。
- **明确批量变更的兼容性保障。** 最初提供的批量变更 GraphQL 操作和 `dcctl bulk-change` 命令自 v1.12 起受兼容性策略保障。就绪检查自 v1.11 起、设备群目标快照自 v1.13 起、设备群状态汇总自 v1.14 起、签名证据自 v1.16 起受兼容性保障。快照能力发现自 v1.18 起受兼容性保障。针对快照执行 `config.set` 仍是需要显式启用的预览功能。`facets.set`、`devices.setEnabled` 和 `groups.membership` 也仍处于预览阶段。
- **控制台中的批量变更。** 拥有整个租户访问范围和设备读取权限的成员可以浏览和筛选批量变更，并查看执行状态、证据状态、执行约定、操作总计及各条目的结果。如果变更具有已封存的分批计划，控制台会显示各批次的计划目标数。
- **基于快照的批量变更。** 在已选择启用 10 万设备快照批量变更且 Pod 清点已收敛的安装中，各副本现在按目标范围分担首次尝试和重试，并接手已离开副本的工作。该选择启用项及其激活要求保持不变，也无需新增配置。
- **声明激活就绪检查。** 写入能力探测超时后会重试一次。已识别为另一服务写入者的 Pod 如果共用数据库凭据，仍会阻止就绪。
- **身份提供商发现审批。** 如果管理员审批期间的刷新替换了发现端点，即使刷新复用了已保存的时间戳，系统也会拒绝该审批。
- **失败事件重放预检（预览版）。** `dcctl replay preflight` 是一个隐藏的诊断命令，用于报告阻止启用重放的问题。v1.18 中的失败事件重放仍处于禁用状态。
- **舰队管理器 Chart（预览版）。** v1.18 发布 `devicechain-fleet` Helm Chart，用于部署舰队管理器观察器。已签名的 `fleet-provider` 镜像及其 HTTPS API 计划随 v2.0 预览版提供。
- **舰队提供方纳管（计划随 v2.0 预览版提供）。** 获得项目权限 `adoption:accept` 后，将可通过 `POST /instance-adoptions` 接受尚未过期的计划。实例会以 `observeOnly` 模式保留在清单中。纳管不会授予执行操作的权限。
- **仪表板导航。** 作者可以添加按设备类型筛选的选择器，并将表格行、地图标记和最新值卡片链接到已发布的详情仪表板。在控制台和仪表板查看器中打开详情时，会保留所选设备和时间范围，也可以返回上一仪表板。
- **仪表板：精确读数和时段变化。** 作者可以使用精确读数初始化图表和指标组件，可以选择图表历史数据的统计量和分辨率，也可以在最新值卡片和统计卡片上显示与上一时段相比的变化。这些选项需要主动启用。对比图表现在会显示精确读数查询错误，并在历史搜索达到页数上限时标明结果不完整。启用这些选项的组件会提示数据源是否无法提供精确读数或用于比较的历史数据。最新值卡片和统计卡片会使用正确的上一时段边界。
- **仪表板：命令复核。** 作者可以要求在命令按钮、滑块、步进器和开关发送命令前进行确认，也可以绑定遥测指标，在命令投递状态旁显示设备最近一次观测到的状态。
- **仪表板：车队表格和设备详情。** 车队表格可显示连接状态、最后活动时间、设备类型、安装位置、区域和选定的元数据，并按这些字段排序。现有仪表板保留当前列。仪表板宿主可注册 `devicechain/entity-info` 卡片来显示单台设备的这些详细信息。
- **仪表板分布视图。** 可为设备的单个测量项添加原始读数直方图或按日显示的日历热力图。仪表板时间范围内的记录数超过扫描上限时，直方图会标明结果不完整。日历按 UTC 标记日期，并区分零值和缺失读数。
- **仪表板：事件复盘。** 作者可以在跟随仪表板时间范围的单设备图表上启用键盘时间选取。将所选范围应用到仪表板后，可通过固定时间范围链接分享事件。事件日志组件按页显示所选设备和时间范围内记录的事件。
- **仪表板：事件历史。** 可添加告警时间线查看每条告警的最新周期，也可添加连接状态变化条查看已记录的连接和断开事件。两个组件均跟随所选设备和仪表板时间范围，并提示读取不完整的情况。
- **仪表板：地图。** 地图可按测量值区间、当前告警严重程度或在线状态为设备标记着色。你还可以按需启用航向箭头和测量值标签，并添加图层，在有权查看的资产位置和区域边界上显示标记。
- **实时平面图和 Markdown。** 在仪表板图片上放置热点，即可查看设备读数并突出显示告警值。使用 Markdown 组件添加包含 HTTPS 链接的操作说明。
- **大屏看板。** 可从查看器下载 ZIP 文件，其中包含可见组件的 CSV 数据和图表图片。查看器会显示数据上次更新时间，并在刷新失败时发出提示。轮播在连接中断期间启动时可以自动恢复。

### v1.17.0 — 批量变更可启用设备并编辑组成员关系 {#v1170-upgrade}

#### 升级到 v1.17.0 前 {#v1170-before-upgrade}

- **升级期间停止 Agent 命令。** 请先完成 command-delivery 的升级，再依赖跨副本恢复机制。收到停止请求的副本会立即停止派发 Agent 提议的命令。其他已升级的副本会在下次成功检查待处理消息时停止派发，通常在一秒内。检查失败或仍有旧版副本时，延迟可能达到 30 秒。普通命令不受影响。在消息代理提供停止请求的共享记录之前，已升级的副本会拒绝派发 Agent 命令。它们会在应用停止请求前尝试记录该请求；即使原消息已过期（七天后）或被移除（达到 1 MiB 上限时），也可恢复已记录的请求。旧版副本不查询此记录。如果记录失败，只有消息代理仍可投递该请求时，其他副本才能接管。如果消息丢失或最后持有该请求的副本停止，请重新发出停止请求。滚动升级完成后，请重新发出在新旧两个版本的 command-delivery Pod 同时运行期间发出的每个 Agent 停止请求：如果旧版副本放弃了最后一次投递，已升级的副本不会收到通知，并会继续派发。
- **AI 推理。** 如果设置了 `inferenceRequestsPerMinute`，请检查换算为每秒请求数后该值是否仍为正数。服务现在会在启动时拒绝换算后舍入为零的速率。常用的小数速率和默认值保持不变。
- **编辑 AI 提供商。** 修改描述时，如果另一位管理员同时停用了提供商，该提供商将保持停用状态。密钥轮换失败时，提供商的设置和版本保持不变。两位管理员同时清除同一模型分配时，只有实际清除该分配的管理员会收到 `true`。
- **批量启用或禁用设备（Preview）。** `devices.setEnabled` 要求具备现有的设备群批量变更权限、强制执行写入协议并确认孤立记录数为零，无需单独开启此功能。请明确列出设备令牌，并将 `devicesSetEnabled.enabled` 设为 `true` 或 `false`。系统会跳过已处于目标状态的设备。每项变更提交后会立即记录 `SERVER_APPLIED`，无需等待设备上报。滚动升级期间，请通过已升级的端点创建变更并查看进度。v1.16 端点可能会误报需要等待设备上报。
- **批量更改静态组成员（预览版）。** 在所有 device-management Pod 升级完成且旧版 Pod 全部停止之前，请保持此功能关闭。旧版 Pod 删除组时可能不会获取成员关系锁。随后，在 device-management 上设置 `DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED=true`，并检查每个 Pod 的 `bulkChangeReadiness`。使用 `groups.membership` 时，请明确列出设备令牌，指定 `groupsMembership.groupToken`（须为静态设备组，且不能是访问范围），并将 `action` 设为 `ADD` 或 `REMOVE`。系统会跳过已处于目标状态的设备。每项变更提交后会立即记录 `SERVER_APPLIED`，无需等待设备上报。
- **静态分组成员管理（预览）。** 在所有 device-management Pod 升级完成且旧版 Pod 全部停止之前，请勿设置 `DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED`，或将其留空或设为 `false`。只有 `true` 能启用该功能，其他值会导致服务无法启动。接受新变更前，服务会确认数据库已强制执行设备属性写入协议，且没有残留的孤立设备属性。
- **滚动升级期间取消批量命令。** 请等所有 command-delivery Pod 都升级到 v1.17 后，再依靠取消操作阻止重试。v1.16 Pod 仍可能在取消后将命令重新入队并再次发送。升级后的 Pod 会拒绝领取已取消批次中的命令。在批次取消后的前 24 小时内，升级后的 Pod 在投递扫描时只会取消该批次中没有投递记录且仍处于排队、暂缓或停放状态的命令，并将数量计入 `devicechain_commanddelivery_batch_cancel_commands_total{disposition="reconciled"}`。取消操作无法撤回已发送的命令。
- **命令交付。** 升级前请检查 `defaultCommandTtlSeconds`。超过 `9223372036` 的值可能导致命令在错误的时间过期或永不过期，因此服务现在会拒绝启动。设为零时仍使用默认的七天有效期。
- **命令用量计量。** 升级会在 command-delivery 中安装数据库触发器，用于统计已接受的命令，包括滚动升级期间旧版 Pod 写入的命令。如果长时间运行的命令写入导致迁移在五次短暂尝试后仍无法获得锁，请等待持有锁的事务结束后重试升级。
- **管理员并发编辑不再相互覆盖。** 在 user-management 和 notification-management 完成升级之前，请避免并发编辑。更新角色、OAuth 客户端的注册信息或身份提供商连接时，如果另一位管理员在服务读取记录之后、写入你的更改之前修改了该记录，服务现在会拒绝你的保存；请重新加载后再次应用你的更改。此前，你的保存会用你加载时的旧值悄悄覆盖对方的修改。GraphQL 客户端还可以向 `updateRole` 传入 `expectedUpdatedAt`，检查自打开角色以来是否有任何更改。批准身份提供商的发现文档时，如果文档在此期间发生变化，也会以同样方式被拒绝。编辑通知策略和重命名通知渠道现在只写入你修改的内容，其他管理员对其他字段的修改会被保留。如果编辑期间该项目已被删除，保存时会提示找不到，而不会将其重新创建。启用或停用 OAuth 客户端只会更改其启用标志，若客户端已被删除则提示找不到；对该标志的并发修改不会被拒绝。
- **控制准入仍处于 SHADOW 模式。** 升级会启用 device-management 和 command-delivery 的数据库触发器。如果长时间运行的写入事务导致迁移三次短暂尝试后仍无法获得锁，请等待事务结束后重试升级。滚动升级期间，旧版就绪检查可能会针对已升级的 device-management 防护报告 `DATABASE_GUARD_INCORRECT`。请在所有 Pod 更新后再次检查。在可确定归属时，这两个服务以及已启用的 update-management 的 PostgreSQL 会话名称会标明构建标识、Pod 和连接池；否则使用 `unattributed`。
- **PostgreSQL 设置。** 升级前，请清除数据库和角色为 `devicechain.control_write` 和 `devicechain.attr_purge_tenant` 设置的默认值，并检查服务器配置和连接启动参数。如果会话继承了任一标记的非空值，写入保护机制的迁移可能会失败。
- **关停设置。** 服务启动时会拒绝超出计时器范围或超过 `terminationGracePeriodSeconds` 一半的 `infrastructure.shutdown.drainSeconds`，即使数值极大也会执行此检查。默认值保持不变。
- **流迁移。** 如果创建流时消息代理的响应丢失，重试迁移时会拒绝起始序列号或主题列表不符的替代流。请先核对错误消息中的预期值，再重试。
- **仪表板共享。** 如果已启用公开链接，请将 `infrastructure.deviceManagement.hostname` 设为 DNS 名称或不带方括号和端口的 IP 地址。主机名无效时，dashboard-management 将无法启动。并发撤销链接时，每个链接只计数一次并生成一条撤销审计记录。保存或回滚草稿时，如果其他仪表板已复用原令牌，系统会返回找不到仪表板的错误。
- **恢复对象前请核对备份身份。** `dcctl restore --plan --force-foreign` 仍允许使用不同的实例或租户身份。即使指定了 `--force-foreign`，`--apply --only object-store` 现在也要求使用来自目标实例的整实例备份（`tenant: "*"`）。其他恢复检查（包括覆盖范围检查）仍然适用。
- **LwM2M 升级。** 调整 `--lwm2m-identities` 文件中身份的顺序后，旧 Pod 重启时不会再混用不同设备的密钥。如果 `dcctl` 提示滚动更新仍在进行，请在更新完成后使用同一文件重新运行升级命令，以移除不再使用的密钥。
- **租户删除。** 即使其他租户在两次轮询之间复用了同一令牌，`dcctl tenant-deletion status --wait` 也会继续跟踪首次查到的删除记录。
- **流恢复和检查点。** 如果 `dcctl` 无法确认自己仍持有集群锁，就会在下一次写入前停止并指出受阻的步骤。重试前，请检查集群连接并确认哪位操作员持有锁。
- **关闭委托确认告警功能。** 将 `DC_DELEGATED_ALARM_ACK_ENABLED` 设为 `false` 前，请检查待接受的邀请和成员角色。关闭预览功能后，受邀人无法接受带有委托确认权限的邀请。要分配相关角色、扩大成员的访问范围或重新启用其成员资格，请先移除这些权限。
- **委托确认告警（预览版）。** 设备管理服务的 GraphQL 架构新增了针对单个客户预览和提交提案、查看自己的回执以及审核、批准或拒绝他人提案的操作。提交提案不会改变告警状态。在 user-management 和 device-management 的所有副本完成升级前，请保持默认设置 `DC_DELEGATED_ALARM_ACK_ENABLED=false`。如需启用，请先在所有 user-management 副本上将其设为 `true`，再由持有 `alarm:write` 和 `role:write` 的管理员为租户自有角色显式授予 `alarm:propose-delegated-ack` 或 `alarm:review-delegated-ack` 权限。参与者需要符合条件的客户范围控制台会话，并对目标告警拥有 `alarm:read`。审核必须由另一人完成，且需在最近 15 分钟内通过二次验证，双方都必须持续符合条件。通配符和服务账号均不能用于提交或审核提案。关闭此开关后，即使是待审核的提案也无法继续审核。
- **设备事件时间戳。** 如果 `maxEventFutureSkewSeconds` 超过 9,223,372,036 秒，请在升级前调低该值。过大的值可能导致溢出，使未来时间戳的限制失效。设备管理服务现在会在启动时拒绝此类值。省略该设置即可使用默认值 300 秒。
- **设备所有权。** 如果恢复时数据库仍不可用，更新后的 device-state Pod 会保留待处理的所有权变更。即使无法保存死信，也会应用有效的变更。在滚动升级期间，旧版 Pod 仍可能接收并确认恢复通知，却未应用相应的变更。请等到所有 device-state Pod 更新完毕后再依赖这项保护。
- **设备状态。** 配置了服务密钥以及 device-management 和 user-management 端点后，升级后的 Pod 会在启动时及此后每十分钟核对设备所有权。即使设备不再上报数据，这些检查也可以修复被遗漏的所有权转移。并发的所有权变更可能使修复推迟到后续一轮。请先完成 device-state 的滚动升级，再依赖这一恢复途径。
- **LONG 属性值必须精确。** 设置 `LONG` 属性、导入 `LONG` 分面值，或以 `LONG` 值创建配置批量变更（无论使用显式设备列表还是快照）时，现在会拒绝无法原值存储的值，例如 `9007199254740993.0`（此前存储为 `9007199254740992`）、`1e-400`（存储为 `0`）或 `-9223372036854775809`（存储为 `-9223372036854775808`）。精确的写法照常接受并按以往方式存储，包括 `3.0` 和 `1e3`（分别存储为 `3` 和 `1000`）；已存储的值不变，升级前创建的批量变更仍按创建时的内容重放。在滚动升级期间新旧 Pod 并存时，由旧 Pod 处理的写入仍可能被舍入。要更正已被舍入的值，请通过已升级的 Pod 重新写入所需的值。
- **批量变更历史记录。** 升级时会为保留的批量变更明细创建新索引。索引创建期间，对这些明细的写入会暂停。如果保留了大量历史记录，请预留更长的升级时间。
- **升级期间的缓存查询。** v1.17 添加列后，每个数据库连接首次重用受影响的缓存语句时，v1.16 Pod 都可能报告 `cached plan must not change result type`（SQLSTATE `0A000`）；同一次升级中再有表结构变更时也可能再次出现。受影响的查询包括批量变更的头记录、明细和运行状态，租户和租户层级，以及等待设备确认的 LoRaWAN 下行记录，此外还有列出或发布出站连接器时的读取。
  遇到此错误时，只读请求可重试一次。当前连接会丢弃失效的执行计划，但重试可能使用其他连接。失败的事务必须回滚后整体重试。如果再次出现此错误，请等待滚动升级完成。请勿仅因此错误而重新提交批量变更或重复写入。后续的定时执行会重试被中断的批量变更处理、过期处理、数据保留或结果确认任务。
- **集群管理提供程序预览版。** 升级前，如果设置了 `DC_PROVIDER_CLUSTER_READERS`，请确认它指向包含 JSON 数组的文件。每个条目只能包含 `project`、`clusterId` 和 `kubeconfig`，每个字段必须出现一次，值必须为非空白字符串。如果条目或 kubeconfig 无效，提供程序会在启动任何读取器之前停止启动。较新版本的提供程序还可以为运行 v1.15.0 或 v1.16.0 的实例制定纳管计划。在此构建中，创建实例和执行操作仍不可用。
- **旧版端点上的分组成员状态。** 通过无法报告服务器已应用计数的端点查询分组成员批量变更时，`dcctl` 会将这些计数显示为不可用，而不是给出数字。请改用已升级的端点重新查询。
- **更换 notification-management 期间告警通知会暂停。** 从 v1.17 起，`dcctl upgrade` 和 Helm 会以 `Recreate` 策略部署 `notification-management`，覆盖 `RollingUpdate` 设置，本次升级及此后该区域的每次发布均如此：所有旧副本都会在任何新副本启动之前停止，配置的副本数保持不变。正在发送的通知可在关闭期间完成告警升级和限流状态的记录。更换期间，通知、提醒和该区域的 API 都会暂停；之后，新副本会在流的保留和重投递限制范围内处理积压的告警。请将升级安排在没有任何策略的静默时段结束、也没有告警抑制窗口结束的时间。升级完成前，请不要修改告警严重程度、静默时段或通知策略，也不要保存已启用的策略：在旧副本停止之前，如果策略在投递期间发生变更，v1.16 副本可能会重复发送同一条暂缓通知。如果旧 Pod 卡在终止状态，请先确认其进程已退出，再强制删除。如果你在 `functionalAreas.notification-management.extraEnv` 中设置了 `DC_NOTIFICATION_ROLLOUT`，请在升级前移除该条目：Chart 现在会拒绝在包含该条目时渲染。在 Chart 之外启动的 `notification-management` Pod 必须设置 `DC_NOTIFICATION_ROLLOUT=Recreate` 才能启动；请仅在上一版本的所有 Pod 都已停止后再启动它。
- **v1.17 升级中断时，请向前恢复。** 不支持降级：v1.17 迁移数据库后，v1.16 Pod 不得再基于该数据库运行。不要运行 `helm rollback`，也不要使用 `--atomic` 升级（它会在失败时回滚）；回滚还可能恢复旧的发布设置，而数据库可能已经变更。如果发布失败或停滞，请排除原因后重新运行 `dcctl upgrade`（仅使用 Chart 的安装请重新运行不带 `--atomic` 的 `helm upgrade`）。如果 `dcctl` 因 Helm release 处于 pending 状态而拒绝执行，请按本节末尾的**处于 pending 状态的 Helm release 一律向前恢复，绝不回滚**处理。
- **升级后的告警严重程度。** 新版进程会在告警满足升级条件时批量核查当前严重程度，即使存储值一致也会核查。确认告警已解除后，系统会停止提醒。如果告警服务无法给出可用的答复，提醒将按存储的严重程度发送，并遵守原有间隔和策略的升级次数上限（`maxEscalations`）；只有再次满足告警升级条件时才会重新核查，已达到上限的告警可能不会再被核查。计数器 `unverified_escalations_total` 分别统计决策次数和成功取得发送权的次数，并区分查询不可用、未找到告警和答复无效三种原因。升级后的 Pod 会识别正在进行的投递；如果在记录首次通知时告警解除，启用了解除通知的策略现在会向收件人发送解除通知。
- **升级前请检查 MCP URL 的端口。** 如果 `resourceUrl` 或 `issuerUrl` 指定了端口，端口号必须在 1 到 65535 之间，MCP 才能启动。MCP 现在会拒绝缺少已存储提案令牌的待审批或已存在提案的提交结果、返回令牌与请求不符的查询结果，以及缺少结果数组或记录总数的提案分页数据。配置计数工具会保留解析器错误，仅在架构验证拒绝该字段时才提示自动化服务版本过旧。
- **成员资格和角色变更。** 在所有 user-management Pod 升级完成前，请避免同时修改某个成员的设置及其角色的权限。现在，系统会依次处理运维人员和租户管理员对同一成员的更改。保存前，服务会重新核对当前成员资格以及你可以授予的角色。如果其他人的并发更改导致请求被拒绝，请重新加载成员信息，检查其角色和访问范围后再重试。
- **数据库迁移。** 如果服务在启动时执行迁移，且数据库连接池的 `maxOpenConnections` 设为 `1`，请在升级前将其调至至少 `2`，或设为 `0` 以使用默认值。现在，服务会在启动时报告配置错误，不再无限等待。迁移锁需要占用一个连接，执行迁移语句还需要另一个连接。
- **租户和套餐等级的修订值是不透明的。** 请原样回传 GraphQL 返回的 `revision`。即使旧版 Pod 的修改没有改变数据库中的修订计数器，已升级的 Pod 现在也能检测到这次中间修改，并以 `CONFLICT` 拒绝过期的写入。滚动升级期间，请继续避免并发编辑租户和套餐等级。在所有 user-management Pod 升级完成之前，如果编辑由旧版 Pod 响应，控制台会不带修订值重试该编辑，因此对同一租户或套餐等级的并发编辑可能被覆盖，且不会返回 `CONFLICT`。
- **AI 和连接器每日用量（预览版）。** 拥有 `usage:read` 权限的运维人员可以使用身份令牌，
  在各自的管理 API 上查询 `tenantInferenceUsage` 和 `tenantConnectorUsage`。
  计数按回执写入时的 UTC 日期汇总，仅表示用量下限，即使计数为零也如此。
  滚动升级期间，如果查询或端点不存在，应将相应数据视为不可用。
- **需要确认的 LoRaWAN 下行消息。** v1.17 的 outbound-connectors Pod 会保存设备回执或消息在发射前已被丢弃的确切记录（`NOT_DELIVERED`），以便在结果发布失败时重试。旧版 Pod 无法将这样保存的结果标记为超时。请保持新版 Pod 运行，以便完成重试。如果报告由 v1.16 Pod 处理且结果发布失败，请在重发命令前核对网络服务器的记录。
- **连接器变更。** 在所有 outbound-connectors Pod 升级完成前，请避免同时重命名和删除同一连接器。在 v1.17 上重命名已发布的连接器时，v1.16 上的并发删除操作无法删除其历史记录和凭据。如果删除时提示冲突，请刷新列表并核对连接器后再重试。
- **告警通知表。** 升级后，通知暂缓期的结束时间和投递租约的到期时间将分开保存。系统还会记录严重级别的变化顺序、所属告警周期以及是否需要核实严重级别。
- **批量变更存储。** 升级后，系统会跟踪计划修订、控制权声明及其判定结果，以及提交速率限制。已脱敏的明细不包含控制判定结果，升级前已脱敏的明细同样如此。
- **租户和套餐修订。** 升级会在服务端为租户和套餐编辑增加修订跟踪。现有记录以及滚动升级期间由旧版 Pod 创建的记录都会自动获得初始修订。
- **命令用量索引。** 命令投递会在继续接收命令的同时，为每日用量计数器构建索引。如果构建中断留下了无效索引，再次运行迁移会将其删除并重建。
- **控制准入表。** 升级会新增数据表，用于保存激活历史、待激活的变更以及控制操作的额度。准入机制仍以 `SHADOW` 模式运行。
- **委托确认告警的审核结果。** 升级后，每份已审核提案的最终决定将与其原始回执分开保存。
- **批量变更规划存储。** 设备管理为批量变更新增规划规格、校验检查点和待清理标记。现有计划保持原有行为，此迁移不会启用快照执行。
- **设备群提供程序存储。** 升级后，系统会跟踪每次操作调度的投递尝试。本版本仍不支持执行操作。
- **出站连接器表。** 升级会新增用于记录 LoRaWAN 确认的帧计数器、重试索引，以及用于处理已确认未发出的下行消息的租约。连接器重命名时，还会通过新增的引用字段关联到特定版本。
- **用量存储。** 升级会为每日设备盘点、已完成的盘点截止记录和导入的用量汇总，以及已接受命令的计数增加存储。命令用量处理会记录进度，以便在中断后继续。
- **服务端点主机名。** 升级前，请将仅包含空白字符的基础设施服务主机名替换为正确的主机名。此类值现在会被视为缺少端点，依赖该端点的服务可能拒绝启动，或使相关功能保持禁用状态。这也包括 LwM2M 和 Sparkplug 数据接入。
- **租户用量新增注册设备数和已接受命令数。** 运维查询 `tenantEventUsage` 现在可以返回 `registeredDevices`（UTC 日末的注册设备总数，包含未发送事件和已禁用的设备）和 `commandsAccepted`（该 UTC 日内接受的命令数）。批量请求中，每台命令获准的设备计一次。幂等重放和投递尝试不增加计数。所有提供服务的 Pod 升级后，可用 `dcctl usage export --include-dimensions` 在 CSV 或 JSON 末尾追加这两个字段；同时使用 `--include-admissions` 时，它们位于准入计数列之后。不可用的日期在 CSV 中为空，在 JSON 中为 `null`；实测为零时显示 `0`。设备数需要经验证的午夜快照，错过截止点的日期将保持不可用。命令数从首个完整计量日开始提供。`complete=true` 仍表示当天 24 个小时的事件汇总均已完成。在对应小时的汇总完成后才存储的事件不会计入。清除租户时，这些数据会与事件用量一并删除。
- **升级期间的设备群快照等级限额。** 请等 user-management 和前端都完成升级后，再编辑五项新的等级限额（`fleetTargetsPerOperation`、`fleetUnpostedLines`、`fleetEvidenceOpenLines`、`fleetRetainedLines` 和 `fleetAttemptsPerSecond`），并重新加载升级前或升级期间打开的控制台标签页。只要提交的 `config` 包含其中任一键，v1.16 Pod 就会拒绝请求，即使其值没有变化；遇到这种情况，请在升级完成后重新加载该等级并重试。由 v1.16 Pod 保存的现有等级编辑会保留这五项限额的最新值（包括已清除的限额）。但升级前打开的控制台标签页仍可能把旧设置提交给 v1.17 Pod，并整体替换现有设置；与删除等级同时发生的 v1.16 保存也可能以旧限额重新创建已删除的等级。升级完成前请勿删除等级。
- **编辑租户和等级。** 在 user-management 和前端都完成滚动升级之前，请勿并发编辑同一租户或等级。升级完成后，请重新加载升级前或升级期间已打开的所有控制台标签页，并重新打开正在编辑的租户或等级。v1.16 版 Pod 可能写回过期的整行数据；从旧版 Pod 加载的记录缺少用于检测冲突保存的修订号，因此旧标签页可能重新提交未修改的字段，即使你只是重命名租户也是如此。
- **`dcctl upgrade` 会保留性能分析设置。** 取消设置初始化时使用的环境变量后，升级不会再从事件存储的预加载列表中移除 `pg_stat_statements`，也不会因此重启 PostgreSQL。性能分析结束后，请在升级时显式设置 `TF_VAR_timescale_statement_stats=false`、`TF_VAR_nats_profiling_port=0` 和 `TF_VAR_nats_profiling_block_rate=0`。消息代理的性能分析接口无需身份验证。升级还会保留消息代理的资源设置、路由压缩模式、事件存储参数和备份计划。如需更改设置，请在环境变量或实例的变量文件中指定新值。
- **在 `dcctl usage export` 中导出准入计数（预览版）。** 添加 `--include-admissions ai`、
  `--include-admissions connectors` 或 `--include-admissions ai,connectors` 可按回执写入时的 UTC 日期
  导出每日计数。即使事件的 `complete` 为真，每项计数的质量仍为 `LOWER_BOUND`（下限）。
  每个所选服务都需要 `usage:read` 权限。升级期间如果所请求的报表不可用，导出将失败且不会发布数据。
  默认的 CSV 和 JSON 输出保持不变。
- **升级后的用量统计。** 每天 UTC 零点前后，设备盘点可能会短暂延迟设备注册表的写入。若错过盘点时间，当天结束时的设备总数将无法提供。汇总已接受的命令时，命令写入也可能短暂延迟。两项任务均设有超时限制。
- **升级前请检查 OAuth 签发者地址。** 如果设置了 `auth.issuerUrl`，请提供主机名或 IP 地址。端口可以省略，也可以指定为 1 到 65535 之间的数值。用户管理服务现在会在启动时拒绝无效值。
- **删除租户。** 如果另一轮清理发现延迟到达的数据，系统会继续保留租户令牌，直到新的等待期结束。请等清理完成后再删除该租户所属的层级。
- **单点登录。** 在同一连接中并发修改同一租户的组映射时，每次修改现在都会替换整组映射。所有用户管理 Pod 升级完成前，请避免并发修改。
- **处于 pending 状态的 Helm release 一律向前恢复，绝不回滚。** 这取代了此前用 `helm rollback` 回滚 pending release 的建议：无论哪个版本，升级停滞时都不要运行 `helm rollback`，也不要使用 `--atomic`。从 v1.17 起，回滚可能会恢复 `notification-management` 旧的发布设置，而数据库可能已经变更。`dcctl upgrade`、`dcctl enable-area` 和 `dcctl disable-area` 会在开始时、做出任何更改之前拒绝处于 `pending-upgrade`、`pending-install` 或 `pending-rollback` 状态的 release，并在持有集群锁之后再次检查。第二次检查时的拒绝不会更改集群中的任何内容，但此时升级可能已经规划了基础设施，消息会列出该规划可能已重写的本地文件。恢复时，请先确认没有其他 `dcctl` 进程正在应用该 release。如果之前的运行已被放弃，请通过实例所在的 kube 上下文，删除卡住的修订版本的记录，即消息中所指命名空间里的 Secret `sh.helm.release.v1.<release>.v<revision>`。这样会保留最后一个已部署的修订版本（如果存在）。仅当命令的每个部分都只由英文字母、数字以及 `-`、`_`、`.`、`:` 或 `@` 组成时，消息才会打印确切的 `kubectl --context=... delete secret` 命令，常见的 shell（POSIX shell、Git Bash、PowerShell）会原样传递这些字符。否则，例如上下文中含有 `/`（如 EKS ARN）时，它会用文字说明该 Secret，不打印任何命令。然后，排除导致之前运行停止的问题，并使用相同的参数和选项重新运行同一个 `dcctl` 命令。

#### v1.17.0 新增内容 {#v1170-whats-new}

- **AI 提供商授权。** 两个请求同时向同一租户或租户等级授予同一 AI 提供商的使用权限时，现在都会成功。两个请求同时撤销同一授权时，只有实际撤销授权的请求才会返回 `true`。
- **自动化配置计数。** 如果租户在刷新等待获取锁期间变为非活跃状态，系统会丢弃刷新结果。如果各设备配置文件的计数与组总数矛盾，系统会将该快照标记为 `MALFORMED_SNAPSHOT`。
- **意图配置计数。** 如果刷新任务在等待数据库锁期间失去租约或租约到期，自动化服务现在会丢弃本次结果，并保留已有的快照（如有）。
- **批量启用和停用设备。** 停用设备时，系统会将断开会话的请求加入队列。即使明细已显示 `SERVER_APPLIED`，会话也可能尚未断开。重新启用设备时，系统会再次发布其最新配置。
- **关闭静态组成员批量更改预览功能。** 在所有 Pod 上关闭预览功能后，静态组成员批量更改操作将无法启动、恢复或继续应用更改。使用 `abortBulkChange` 可释放运行中或已暂停的操作占用的调度名额。已应用的更改会保留。未启动的计划仍会到期，原有的保留规则继续生效。
- **撤销批量变更。** 批量撤销仅支持基于显式设备列表的 `config.set` 变更；`facets.set`、`devices.setEnabled`、`groups.membership` 和基于快照的变更均不支持。要撤销已应用的变更，请提交新的操作，恢复设备原有的状态、组成员关系、分面或配置值。
- **批量变更到期处理。** 如果服务无法根据现有证据判定某条明细的结果，会保留该明细以便后续核查。这不会影响其他明细到期时的处理。
- **`@devicechain/client`。** 使用新增的 `outbound-connectors/admin` 区域查询连接器用量。该区域默认使用身份令牌。若要在退出登录或切换租户后停止发送请求，可传入可选回调 `RequestOptions.ownsSession`，仅当原会话仍是当前会话时才返回 `true`。客户端会在每次发送请求前调用它，包括发现架构和收到 HTTP 401 后重试时。如果返回 `false`，客户端会停止本次发送并报错 `session changed`。
- **命令控制就绪检查。** 如果同一设备的多条活动命令记录的控制范围不一致，就绪检查会将相关判定标为已过期。强制执行仍未开启。
- **命令投递。** 设备通过 HTTP 确认收到双向命令后，即使最近一次事件来自 LwM2M，也不会再次收到该命令。所有 command-delivery Pod 升级完成后，在投递失败或设备不可达时取消批次，也会阻止相关命令重新进入投递队列。
- **命令投递会拒绝不一致的设备身份。** 当设备管理对身份查询返回了未被请求的设备令牌，或同一令牌出现两次时，命令投递会拒绝整个应答，而不是使用其中一部分。这可防止单个和批量命令提交以及暂存命令的协调依据不一致的设备信息行事：命令会被拒绝或重试，而不会发送到错误的设备。
- **命令提案。** 现在，即使在页面加载期间收到新提案，每页显示的命令提案列表和总数也会反映同一时刻的数据。
- **命令投递。** 如果传输层在等待消息代理确认超时前已确认下发，命令将保持 `SENT` 状态，仍可接收设备的响应。超时不再导致重复下发，也不会将命令标记为未送达。
- **轮询命令。** v1.17 的准入控制仍处于 `SHADOW` 模式。请继续按原有流程轮询和确认命令。本版本尚未启用新的准入检查行为。该行为会将每次轮询的扫描范围限定为扫描开始时已排队的命令，即使后续命令领取失败或被推迟，也会返回已成功领取的命令。
- **每日用量中的已接受命令数。** 如果一段时间内没有查询用量，命令投递服务会分批补算积压的数据。补算期间仍可查询已结算的日期。如果缺少最近某天的数据，请再次查询以继续补算。
- **并发删除连接器。** 如果两个请求同时删除同一连接器，后一个请求可以直接完成，无需再次删除。如果该令牌已被其他连接器占用，后一个请求会报告冲突。
- **控制台。** 如果您在租户切换完成前又选择了其他租户，只有最后一次选择才会生效。滚动升级期间，如果保存规则的重试正在等待令牌刷新，切换租户或退出登录也会取消该重试。
- **控制台。** 滚动升级期间，如果您切换租户或退出登录，控制台会停止重试保存规则。如果您在切换租户时退出登录，即使切换随后完成，您也会保持退出状态。
- **命令控制就绪检查。** 检查某类排队命令时反复超时，不再阻止 command-delivery 刷新该租户其他类型排队命令的控制判定，因此这些类型的控制就绪证据会保持最新。强制执行仍未开启。
- **准入控制预览。** 租户就绪检查分别报告 `prepared` 和 `active`。原有字段 `ready` 的值与 `prepared` 相同。每个写入进程的检查结果新增了 `writerProtocol`、`canEnforce` 和 `transports`。升级时可以省略完整的写入进程清点。本版本的写入进程仍报告强制执行不可用，因此仅凭完整清点无法使租户达到 `prepared` 状态。强制执行保持关闭，`active` 仍为 false。
- **仪表板共享。** 如果在验证共享请求期间，原仪表板被删除且另一个仪表板复用了它的令牌，请求现在会返回 `NOT_FOUND`。新仪表板的共享对象和共享链接保持不变。
- **`dcctl` 帮助现在将布尔标志显示为 `--flag[=true|false]`。** 与之前一样，`--flag` 等同于 `--flag=true`。要关闭该选项，请使用 `--flag=false`。现有命令和脚本仍可照常使用。
- **`dcctl` 租户删除状态。** 如果服务器为正在删除的租户返回空字符串 `purgeEpoch`，`dcctl tenant-deletion status` 现在会报错，避免误报先前租户的删除结果。
- **委托确认告警的限制。** 每份提案最多包含 100 条告警，每个成员身份每小时最多提交 10 份提案。提案提交后最迟一小时失效，请查看回执上的到期时间并在此之前完成审核。
- **委托确认回执。** 只要有一条目标告警对你不再可见，回执中的 `targetsWithheld` 就会设为 `true`，`requestId`、`rationale` 和 `digest` 均返回 `null`。
- **委托确认告警（预览版）。** 如果提交响应丢失或仍在等待响应，请在同一会话中使用原请求 ID 和预览摘要重试相同的请求。只要你仍有提交权限，即使提交后告警再次触发或设备已转移给其他客户，重试也会返回原回执。回执只显示你目前有权查看的告警。失去 `location:read` 权限后，请刷新访问令牌，以便继续审核不涉及位置的告警。
- **租户角色编辑器。** 即使角色具有 `*` 权限，控制台也只会勾选已显式授予的委托确认告警权限。关闭预览功能后，仍可查看和移除已授予的权限。重新启用预览功能后才能再次授予这些权限。
- **并发运行 `dcctl destroy`。** 在同一台机器上对同一实例同时执行两次销毁操作时，因集群锁被占用而遭拒的进程不再删除另一进程的本地标记。如果销毁中断，该标记会继续阻止初始化和升级。
- **设备缓存的解码计划不会在超过陈旧上限后继续提供。** 当无法询问 device-management 时，事件源会在
  有限时间内继续提供设备最后一次经过认证的解码计划。此前，在询问 device-management 期间越过该上限的
  计划仍会被提供；现在该上限在给出答复时判定。
- **设备告警。** 在规则触发告警的同时删除设备，已删除的设备将不再遗留活动告警。所有 device-management 副本升级完成后，此修复将全面生效。
- **复用设备令牌。** 已升级的 device-state Pod 只会将延迟到达的删除应用于其所指的设备注册记录，因此复用该令牌的替换设备会保留其实时状态、读数和位置。滚动升级期间，在旧版 Pod 被替换之前，它仍可能将该删除应用于替换设备。
- **设备状态核对。** 如果核对设备时查询结果中出现未请求或重复的设备令牌，设备状态服务会保留受影响页面中的所有记录。
- **设备状态。** 如果设备在首次上报之前更换了所有者，设备状态不会记录这次变更。设备首次出现时，所有者以其首次上报所携带的为准。在下一次所有权检查将其更正之前，这些所有者（即使是原所有者）都可以看到设备的状态、读数和位置。如果已配置所有权对账，该检查每十分钟运行一次；并发变更或查询失败可能使更正推迟到之后的某一轮。早期版本的行为与此相同。滚动升级期间仍在运行的上一版本 Pod 可以正常读写这些设备。
- **设备状态。** 如果 Pod 在数据库中断期间处理所有权变更的最后一次投递时停止，接替它的 Pod 可在恢复记录可用时从消息代理恢复该变更。原所有者随即失去访问权限，无需等待设备再次上报。设备状态服务还会在更新已存储的读数之前拒绝超出支持范围的设备注册标识符。
- **设备所有权。** 延迟到达的所有权更新会遵循已确认的转移结果，且只应用于其所指的设备，因此实时读数始终与正确的设备关联，替换设备的所有者只能看到替换设备的读数。滚动升级期间，仅变更所有权不会再使设备显示为不活跃。
- **需要确认的 LoRaWAN 下行消息。** 每轮重试时，服务会先处理已记录的设备确认，再检查逾期命令是否超时。
- **事件历史记录。** 删除实体时，即使并发的事件写入在首次清理后才完成，系统现在也会清除该实体与早期事件之间的失效关联。
- **事件流重置后可恢复事件处理。** 如果重新创建事件流后未能重建消费者，下一任主节点会重试。新事件无需等到事件流达到原来的序列号即可触发规则。如果主节点在发布最后一条检测结果时失去租约，现有检查点将留给下一任主节点使用。
- **降低事件处理服务启动时的内存占用。** 在大规模设备部署中，服务启动和主节点切换时所需的内存更少。服务逐行读取设备清单，且只查询具有检测状态的设备的生命周期记录。
- **事件处理中的自动修复。** 即使修复中途失败，运行中的规则引擎仍会应用已保存的设备列表和阈值变更。对于未能加载的规则变更和删除操作，引擎会重试，且不会覆盖已生效的更新版本的设备配置文件。修复过程中发现设备已删除时，系统会清除其检测状态，以便复用同一令牌的新设备可以再次触发告警。
- **舰队管理器 Helm Chart。** 直接渲染 `devicechain-fleet` 时，即使已指定 `image.digest`，也必须设置 `image.tag`。还可按需配置 `image.registry`、`image.pullPolicy`、`imagePullSecrets`、`resources.requests` 和 `resources.limits`。
- **舰队管理器安装（预览）。** `dcctl fleet-manager install --kube-context <context>` 使用 `dcctl` 内置的 `devicechain-fleet` chart 在管理集群上安装舰队管理器：`FleetManager` 定义、集群中唯一的 `FleetManager` 记录，以及本版本 operator 镜像（按 digest 固定）的一个副本，它只观察该记录。它使用管理集群中对 `FleetManager` 资源只有只读权限的服务账号运行；不需要受管实例的凭据，不修改任何实例，也不执行任何舰队操作。再次运行会升级同一个 release；`dcctl fleet-manager uninstall --kube-context <context> --yes` 会将其删除，并保留该定义和命名空间。如果安装时使用了非默认命名空间，卸载时也要通过 `--namespace <namespace>` 指定该命名空间。本版本中该 chart 不发布到 chart 仓库。实例集群以及 `dcctl install` 管理的 operator 不受影响。参见[舰队管理器](./fleet-manager.md)。
- **舰队管理器安装选项。** 添加 `--dry-run` 可检查集群并生成部署清单，不会改动集群。使用 `--namespace` 指定安装命名空间，使用 `--registry` 指定镜像仓库。要选择特定版本的 operator 镜像，请用 `--image-tag` 指定发布标签，还可配合 `--image-digest` 将镜像固定到指定摘要。
- **基于快照的批量变更（预览版）。** GraphQL 架构为 `createBulkChange` 的输入新增了 `snapshotToken`、`snapshotKeys` 和 `snapshotWaves` 字段；基于快照的变更须提交空的 `deviceTokens` 列表。通过 `bulkChangeSnapshotCapabilities` 查询快照能力的功能仍处于预览阶段（Preview），新版审核协议最多支持 16 个配置键。滚动升级期间，v1.16 Pod 返回 `contractVersion: 1` 和 `maxKeys: 1`，v1.17 Pod 返回 `contractVersion: 2` 和 `maxKeys: 16`。除非下文所述的设备群规模预览已开启并在响应的副本上生效，否则该副本返回 `maxTargets: 256` 和 `startActivated: false`，设备令牌仍需像以前一样显式列出。从 v1.16 起，无需启用任何开关即可通过 `createFleetTargetSnapshot` 创建最多包含 100,000 台设备的目标快照；v1.17 的预览开关只控制能否基于该快照创建和执行批量变更。
- **设备群大规模批量变更（预览版）。** 在测试环境中，将 `fleetSnapshotScalePreview.enabled: true`（默认为 `false`）加入你的 values 文件，并通过 `dcctl upgrade --values` 应用；该文件会替换实例上记录的 values，因此请在其中包含其他已记录的值。租户套餐须允许所请求的规模，最多 100,000 台设备：套餐未设置限额时，基于快照的变更最多 10,000 台设备、20,000 条待提交行、每秒 50 次尝试，因此请先调高 `fleetTargetsPerOperation` 和 `fleetUnpostedLines`（如需更快下发，还要调高 `fleetAttemptsPerSecond`）。启用预览的每个 device-management 副本都会获得列出所在命名空间内 Pod 的只读权限。副本须连续 30 秒确认所有 device-management 副本均运行同一镜像且已启用预览。在此之前，该副本的 `bulkChangeSnapshotCapabilities.startActivated` 保持为假，也不会下发任何批量变更，包括使用显式设备列表的变更。只有当容器运行时为 device-management 镜像报告镜像仓库摘要（`…@sha256:…`）时，预览才会开启；直接加载到节点、没有摘要的镜像会使预览保持关闭。启用后，请确认 `startActivated` 变为真，否则请重新禁用预览。
- **下发速率：v1.17 不对 100,000 台设备的性能作出承诺。** 本版本未对设备群规模批量变更进行性能认证，而是按目前实测的速率将其作为可选预览功能提供。默认请求速率为每秒尝试 10 次，若套餐上限更低则以该上限为准。请求更高速率时，测试集群中单次变更每秒约下发 60–130 行（100,000 台设备约需 13–28 分钟），具体取决于集群和遥测负载。在每秒接收 1,500 个事件的单副本集群中，下发期间 MQTT 发布确认时间的第 99 百分位从 16.4 毫秒升至 27.6 毫秒（+68%）。每秒下发 300 行的目标计划在 v1.18 中实现。
- **停用预览前，请先处理完所有批量变更。** 停止提交新请求，等待待处理的变更完成或将其取消，并确认所有正在进行的下发操作均已结束。滚动启用或停用期间，两种限速方式可能短暂并存，部分副本沿用原有限速规则，其他副本则使用设备群规模的限速规则。即使 Pod 清点结果已使预览功能停止生效，正在下发的变更仍可能随后在数据库中提交。清点无法发现 Pod 被强制删除后仍在运行的进程。启用前请确认没有此类进程。启用期间，只有在进程已停止，或其数据库访问权限已被切断并将一直保持到进程停止时，才能强制删除 device-management Pod。停用预览后，租户自身的批量变更配额只统计显式设备列表，因此遗留的快照任务不会阻止新的显式列表变更；实例级配额仍统计全部任务。在滚动切换期间，启用和未启用预览的副本对同一创建请求可能给出不同结果。
- **设备群快照配额（预览版）。** user-management 和前端完成滚动升级、并重新加载此前打开的控制台标签页后，运维人员可以按套餐设置每次操作的目标数、待提交行数、等待证据的行数、保留行数和每秒提交尝试次数上限。未设置上限时，`tenantGovernance` 的相应新字段返回 null。仅设置这些配额不会启用基于快照的批量变更（这需要单独开启设备群规模预览），也不会改变显式设备列表的限制。
- **各套餐的快照配额上限。** `fleetTargetsPerOperation`、`fleetUnpostedLines` 和 `fleetEvidenceOpenLines` 的上限均为 100,000，`fleetRetainedLines` 的上限为 500,000，`fleetAttemptsPerSecond` 的上限为 400。
- **分组关联。** 服务现在会协调关联的增删操作与分组删除操作。如果分组或设备已被删除，新增关联的请求会失败，避免留下指向不存在对象的关联。
- **暂缓发送的告警通知。** 暂缓期结束后，即使某项策略的重试记录保存失败，服务仍会记录其他策略下已成功送达的通知，避免在投递租约到期后重复发送。
- **告警提醒。** 如果首次通知暂缓发送期间告警的严重程度降低，后续提醒将按较低的严重程度发送。如果调度期间严重程度发生变化，提醒将等到下一轮再处理。对于共享同一告警的策略，如果某条策略所有符合条件的投递目标都被跳过，该策略的剩余重试次数将保持不变。
- **集成上行消息。** 集成凭据被拒绝后，尚未完成的查询不会再将过时的解码方案写回缓存，从而避免影响后续上行消息的路由或计入租户配额的读数数量。
- **集成请求。** 设备查询发现集成已停用时，针对同一令牌且仍在进行的身份验证现在会返回 HTTP 403，而非 401。轮换某个集成的令牌时，不再清除同一租户下其他集成缓存的解码方案，也不会中断这些方案的刷新。
- **集成请求。** 设备管理服务拒绝某个凭据后，尚未完成的身份验证不会再将该凭据写回缓存。如果解码器查询失败时，缓存的解码方案已达到 15 分钟的有效期上限，发送方会收到 HTTP 503 响应，可以重试。
- **大规模吊销、资产移动和角色编辑。** 吊销预配配置文件下的设备、停用信任锚、将拥有大量直接子资产的资产移到新的父资产下，以及在大型租户中修改租户角色的权限或成员、角色时，系统现在会分批处理大量记录。涉及超过 65,535 台设备、直接子资产或成员时，这些操作不再失败；此前它们会失败且不做任何更改。
- **控制准入就绪检查。** 管理员现在可以通过就绪检查确认批量变更台账支持控制权声明。控制准入仍处于 SHADOW 模式。系统会继续记录哪些操作原本会被拒绝，现有批量变更照常执行。
- 如果设备管理或命令投递服务未返回提案，或返回的提案缺少令牌，MCP 工具 `get_proposal` 现在会报错。此前，查询可能返回空提案并显示成功。
- **分钟级汇总。** 新数据块的时间跨度从 70 天缩短至 7 天，保留策略可更早释放磁盘空间。现有数据块的时间跨度保持不变。
- **告警通知。** 告警再次触发后，上一周期延迟到达的降级事件不会再阻止当前告警升级。服务一旦检测到租户已删除，就会停止重试发送通知。
- **告警通知。** 迟到的严重程度变更不再将提醒导向过时的路由。某个渠道超时后，未尝试发送的其他暂缓通知不再因此消耗重试次数。所有 notification-management Pod 升级完成后，修改静默时段会保留正在进行的发送。由旧版本暂缓的通知可能要等到原定时间才会发送。
- **滚动更新状态。** 即使只有 Pod 规约中的镜像索引摘要发生变化，Operator 也会重新评估 `RolloutComplete`。如果无法读取节点信息，Operator 仅在需要根据节点平台验证运行中的镜像时才会在 30 秒后重试。
- **设备更新。** 当两名操作员同时为同一设备的同一组件分配不同的更新时，被拒绝的请求现在会返回
  `UPDATE_IN_PROGRESS`。如果重复发送的最终报告与已记录的结果矛盾，系统将不再据此更正已安装版本的记录。
- **出站连接器。** 如果删除连接器时有人将其重命名，删除操作现在可能会提示冲突。请刷新列表后再试。删除操作也会清除刚刚发布的版本。对于需要确认的 LoRaWAN 下行消息，如果发布结果失败，服务会保留设备的确认信息以便重试。查找链路时，删除无关连接器也不会再导致系统漏掉第二个匹配的目标。在所有 outbound-connectors Pod 升级完成之前，由旧版 Pod 处理的删除请求，如果恰逢该连接器被重命名，仍可能删除一个从未发布的连接器及被重命名连接器的凭据，或删除占用了旧名称的新连接器。滚动升级期间，请不要同时重命名和删除同一个连接器。
- **回滚连接器。** 即使其他连接器复用了原令牌，回滚操作也会返回实际更新的连接器。

- **连接器重命名**时，如果原连接器的标识已变更，系统会拒绝过期的请求。重命名成功后，即使其他连接器立即占用了新标识，系统返回的仍是本次更新的连接器。
- 对于 **LoRaWAN 确认下行消息**，如果网络服务器确认下行消息在发送前已被丢弃，重试发布响应时会保留 `NOT_DELIVERED` 结果。
- **出站发布。** 如果连接器查询受阻，查询会在消息代理重新投递消息之前超时。服务在此次尝试中不会发送数据。如果最后一次尝试时查询仍然超时，该消息将进入死信列表。
- **仪表板分享链接。** 将服务器时钟往回拨不再重置该服务器上每个链接的请求额度。超出限额的请求可能会收到 HTTP 429 响应。
- **直接写入 SHARED 属性。** 锁定设备前，服务会等待最多 100 毫秒以获取控制判定所需的信息，并记录 SHADOW 模式下的判定结果，例如 `ADMITTED` 或 `MANUAL_OVER_HOLD`。如果信息未及时返回、无法获取、无效或已过期，或是无法确定适用范围，判定结果仍可能为 `UNKNOWN`。批量变更和导入仍然只检查当时已有的信息，无需等待。SHADOW 模式下的判定不会阻止写入。
- **数据库快照。** 选择用于恢复到保留期起点的备份时，Operator 现在会跳过正在删除的备份。
  如果保留期超出可表示的范围，Operator 会报告 `SnapshotRetentionInvalid`，保留该计划的所有快照，
  并保持上次成功检查的时间不变。
- **维护窗口的应用更加可靠。** 即使创建窗口时正在评估另一条告警，创建该窗口的副本现在也会将其
  应用于下一条符合条件的告警。已缓存窗口的副本会在评估下一条告警时检测到窗口替换。如果副本上次
  查询时发现某个租户没有窗口，就只会每五秒重新查询一次。因此，在其他副本上创建的窗口最多可能
  需要五秒才能在该副本上生效。仍在运行旧版本的副本在升级前会保持原有行为。
- **租户删除与事件采集。** 如果事务回滚恢复了对正在删除的租户的写入限制，服务现在会拒绝同一事务中针对该租户的后续写入。更改保留策略时，如果 JetStream 创建消息流超时，除非替代消息流的起始序列号和主题与请求一致，否则迁移将停止。
- **并发更改租户。** 同时向某个租户添加成员并删除该租户时，只有一项操作能成功。所有 user-management Pod 升级完成后，此保护措施才会全面生效。
- **租户删除。** 如果其他副本已完成删除，延迟执行的清理任务会停止，以保护复用同一令牌的新租户发送的消息。如果无法保存清理结果，下次确认数据已清空时，系统会重新计算稳定等待期和令牌保留期。
- **租户和等级编辑冲突。** 升级完成后，如果其他操作人员先保存了更改，控制台会保留您的租户或等级表单草稿，并提示您查看最新设置后重试。例如，修改等级限额时，不会覆盖他人刚启用的双因素身份验证要求。冲突的等级重排序则会重新加载当前顺序。GraphQL 客户端可以将记录的 `revision` 作为 `expectedRevision` 提交，或在调整等级顺序时将原顺序作为 `expectedOrder` 提交。若不匹配，系统会返回 `CONFLICT`。省略这些检查时，更新将无条件执行。
- **并发编辑套餐。** 所有 user-management Pod 升级完成后，省略 `config` 的套餐编辑会保留并发修改的限额。更新后的控制台在编辑套餐时会省略未修改的字段。被接受且包含 `config` 的编辑会整体替换设置；`expectedRevision` 已过期的编辑会被拒绝。省略 `tierToken` 的租户更新会保留并发进行的套餐调整。治理查询和管理员租户列表会一起读取每个租户及其套餐。
- **无法读取的事件与已删除的租户。** 已升级的 event-management Pod 会在报告无法读取的事件之前检查租户的删除状态。如果该租户的写入已因删除而被阻止，则不会创建该事件的归档。如果无法读取该状态（例如数据库中断期间），故障记录仅包含元数据。已排队的报告以及升级期间由旧版 Pod 处理的报告保持原有行为。可读取的事件照常存储。
- **设备更新。** 如果数据库已提交上传记录，但确认消息丢失，已验证的内容仍然可用。如果制品在下发前已停用，系统会拒绝直接分配并暂停批量部署，暂停原因为 `ARTIFACT_NOT_ASSIGNABLE`。
- **设备更新。** 如果平台已为该设备同一组件记录了时间更晚的观测结果，迟到的清单报告将无法再把更新状态从 `UNKNOWN` 改为 `UPDATED` 或 `FAILED`。所有 update-management 副本升级后，此修复将全面生效。
- **演示查看器中的读数标识。** 现在可以区分预览读数、实时数据和回放数据。看板会显示模拟录制日期和运行 ID。嵌入式回放若将时间戳调整到当前时间，会给出相应提示。
- **带签名的 Webhook。** 查询访问令牌和签名密钥现在共用一个超时时限。获取令牌耗时越长，留给密钥查询的时间就越少。
- **控制声明就绪检查可容忍短暂繁忙的证据读取。** 当命令中继与 command-delivery 的纠正性同步占满两个证据槽位时，就绪检查现在会在原有的时间预算内，对这种繁忙拒绝最多重试 100 毫秒，而不是直接报告证据不可用。若证据仍不可用，device-management 日志会给出错误类别（例如 `command_evidence_busy` 或 `deadline_exceeded`），但不包含数据库细节。
- **已知问题：控制保留的 SHADOW 记录可能出现缺口。** 当多个租户在同一秒向处于控制保留状态的设备发送计划命令时，device-management 可能因繁忙而拒绝读取证据。此时，判定结果会记录为 `UNKNOWN`，原因为 `CLAIM_STORE_UNAVAILABLE`，而不是 `WOULD_REFUSE`；device-management 日志会显示 `command evidence reader is at capacity`。由于 v1.17 的控制准入仍处于 SHADOW 模式，命令会照常发送。请将此类记录视为证据缺失，而不是没有控制保留的依据。早期版本也存在此行为。
- **本地 kind 集群可选的 Docker Hub 镜像源。** 将 `DCCTL_KIND_DOCKERIO_MIRROR` 设置为某个镜像仓库主机（例如 `mirror.gcr.io`）后，`dcctl` 创建的 kind 集群会先通过该主机拉取 `docker.io` 镜像，失败时回退到 Docker Hub。默认不设置，此时不会有任何变化。该值必须是纯主机名（不含协议和路径），可带端口；`dcctl` 会拒绝其他任何值，并在已设置该变量时打印所使用的镜像源。
- **为租户强制启用 MFA 或单点登录，要么全部生效，要么完全不生效。** 更改以及随后对租户的重新读取现在在同一个事务中完成。如果写入后无法重新读取该租户（例如它恰好在同一时刻被清除），更改会被回滚且请求失败，而不会对一项实际已保存的更改报告失败。

## 较早版本 {#older-releases}

新增次版本发布线时，最早一条完整记录的发布线会以简短条目移到此处。在网站仍发布该版本期间，每个条目链接到该版本文档中的完整说明（保持其发布时的内容）；网站保留最近的四个版本，指向更早版本的链接会改为打开本页中该版本的条目。每个条目还链接到其 GitHub 发布页面。所有版本都列在 [GitHub Releases](https://github.com/devicechain-io/devicechain/releases) 上。

### v1.16.0 — Instance 存储在受保护的滚动升级下切换到 v1 {#v1160-upgrade}

<ReleaseNoteAnchor id="v1160-before-upgrade" /><ReleaseNoteAnchor id="v1160-whats-new" />

完整说明：[v1.16 文档](/1.16/deployment/releases-and-upgrades#v1160-upgrade)。GitHub 发布：[v1.16.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.16.0)。

### v1.15.0 — 权限检查跟随登录会话，Instance API 的基础工作以预览版提供 {#v1150-upgrade}

<ReleaseNoteAnchor id="v1150-before-upgrade" /><ReleaseNoteAnchor id="v1150-whats-new" />

完整说明：[v1.15 文档](/1.15/deployment/releases-and-upgrades#v1150-upgrade)。GitHub 发布：[v1.15.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.15.0)。

### v1.14.0 — 批量变更证据经过签名供审计人员离线核验，仪表板可以通过链接共享 {#v1140-upgrade}

<ReleaseNoteAnchor id="v1140-before-upgrade" /><ReleaseNoteAnchor id="v1140-whats-new" />

完整说明：[v1.14 文档](/1.14/deployment/releases-and-upgrades#v1140-upgrade)。GitHub 发布：[v1.14.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.14.0)。

### v1.13.0 — 控制决策在影子模式下记录，意图的变化可以持续跟踪 {#v1130-upgrade}

<ReleaseNoteAnchor id="v1130-before-upgrade" /><ReleaseNoteAnchor id="v1130-whats-new" />

完整说明：[v1.13 文档](/1.13/deployment/releases-and-upgrades#v1130-upgrade)。GitHub 发布：[v1.13.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.13.0)。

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
