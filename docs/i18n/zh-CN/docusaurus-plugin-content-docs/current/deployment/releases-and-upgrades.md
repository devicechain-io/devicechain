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

- **[v2.3](#v230-upgrade)**: [v2.3.0](#v230-upgrade)
- **[v2.2](#v220-upgrade)**: [v2.2.0](#v220-upgrade)
- **[v2.1](#v210-upgrade)**: [v2.1.0](#v210-upgrade)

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
镜像支持多架构（`linux/amd64` 和 `linux/arm64`）。服务采用 distroless nonroot 基础镜像，以非特权用户运行，无 shell，攻击面很小。控制台在 Alpine 上以非特权用户运行 nginx。

注册表公开，因此拉取已发布镜像无需凭据。

## 安装指定版本 {#installing-a-specific-version}

在[发布页面](https://github.com/devicechain-io/devicechain/releases)下载所需版本的 `dcctl`。
在两条命令中使用同一版本标签。以下示例创建本地实例。

```bash
dcctl install local --compact --version "<version>"
dcctl bootstrap local devicechain --host localhost --no-tls --version "<version>"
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
  --set-string image.tag="<new-version>"

rm dc-values.yaml   # 此文件包含实例机密
```

:::warning 保留原值：只使用 `--set image.tag=…` 不会成功
陷阱在 Helm 的规则。完全**不传**值的升级会复用 release 已有值。
但只要传入*任何*值，包括升级必需的单个镜像版本 `--set`，Helm 就从 chart 默认值开始，
安装时设置的所有内容都消失。包括实例根密钥，没有它无法读取运行中实例的已存储密钥。

如果由 Helm 写入配置 Secret，缺少根密钥时 chart 会拒绝渲染。以 v1.18 为例：

```
instance.config.infrastructure.secrets.rootKey is required when Helm writes Secret dci-devicechain-config entry instance. Supply a base64-encoded 256-bit key there so v1.11 pods can start, and keep the deployed key unchanged on upgrade.
```

`--reuse-values` 也可用，但 chart 默认值跨版本改变时，它会无声保留旧条目。
因此更建议导出值，并通过 `-f` 传入，让你能够看到它们。
:::

:::caution 实例配置来自你管理的 Secret 时
通过 `instance.existingSecret` 挂载非 chart 写入的 Secret，即 External Secrets 和 sealed-secrets 常用形态，
必须通过目标 chart 的检查。只要有一项检查失败，`helm upgrade` 就会**拒绝渲染**，现有 release 保持原样。

- **Secret 必须命名为 `dci-<instance.id>-config`**，位于实例命名空间。
  其他名称会被拒绝，因为 `dcctl` 按这个固定名称读回配置，判断实例是否存在；
  缺少 Secret 会被视为新安装，重跑会在运行中的实例上生成新的根密钥、数据库和代理凭据。
  如果 Secret 使用其他名称，升级前以此名称重新创建，例如 External Secrets 的 `target.name` 或 sealed secret 的 `metadata.name`。
- **必须提供 `instance.existingSecretChecksum`**：Secret `instance-runtime` 键下文档的 SHA256，64 个小写十六进制字符。
  在线升级时，Helm 会读取两个 Secret 来核对根密钥，但只检查校验和的格式。校验和变化会触发 Pod 重启以加载新配置。如果沿用旧校验和，即使凭据更新成功，Pod 也可能继续使用旧凭据。每次修改文档后都要重新计算：

  ```bash
  kubectl get secret "dci-<instance.id>-config" -n "dci-<instance.id>" \
    -o jsonpath='{.data.instance-runtime}' | base64 -d | sha256sum | cut -d' ' -f1
  ```

- **`networkPolicy.enabled` 开启时必须提供 `networkPolicy.externalConfigPorts`**，
  用 `nats` 和 `rdb` 键重述文档中的代理和数据库端口。
  否则 chart 从自己的默认值读取，端口不一致会无声阻断服务自身出站流量，表现为代理或数据库中断。
- **同时开启 `metrics.enabled` 和 `metrics.natsPodMonitor` 时必须提供 `metrics.natsBrokerHost`**，即文档中的代理主机名。
  代理位于实例命名空间时使用短 Service 名，位于其他位置时使用 `<service>.<namespace>`。
  它决定 PodMonitor 监视哪个命名空间；不一致的默认值会导致什么也不监视。
  也可设置 `metrics.natsPodMonitor=false`。
- **必须设置 `instance.existingRootKeySecret`**：设为 `dci-<instance.id>-root-key`，即实例命名空间中的
  Secret，其 `rootKey` 条目保存实例原始的 base64 256 位密钥。同一把原始密钥还须保留在
  `dci-<instance.id>-config` Secret 的 `instance` 条目中；两者不一致或缺少任何一个，渲染都会被拒绝。
  升级时切勿更换密钥。

- **从 `instance-runtime` 的 JSON 中移除 `infrastructure.secrets.rootKey`。** 保留原来的 `instance` 条目，确保 v1.11 的 Pod 仍能启动。
- **提供 device-management 的迁移 Secret。** 升级前必须已存在 `dci-<instance.id>-config-device-management-migrate`，其 `instance` 键下存放只保留 `persistence.rdb` 的实例文档。将该条目的 SHA-256 填入 `instance.areaMigrateConfigChecksums.device-management`。v1.18 及更早版本的 chart 不要求提供它。
- **如果启用 `automation`**，请创建专用数据库账号，把凭据 Secret 的名称填入 `instance.areaDatabaseSecrets.automation`。在 `dci-<instance.id>-config-automation` 中放入精简的运行时配置，在 `dci-<instance.id>-config-automation-migrate` 中只放数据库配置。将两个 Secret 的 `instance` 条目的 SHA-256 分别填入 `instance.areaConfigChecksums.automation` 和 `instance.areaMigrateConfigChecksums.automation`。

请按目标 chart 生成配置。加入 `infrastructure.shutdown` 和 chart 在 `infrastructure.tokenAudience` 下推导出的令牌受众。未部署 AI 推理时移除 `infrastructure.aiInference`，未启用跟踪时移除跟踪配置，`infrastructure.egress.devAllowedDestinations` 为空时也将其移除。
:::

<a id="zero-downtime-upgrades"></a>

:::caution 仅用 chart 安装的实例还需注意两点
- **使用 `instance.existingSecret` 时，请自行创建所需的 `instance.configMountSecret` 副本。** chart 不会代为准备它，而 `dcctl upgrade` 也不适用于仅用 chart 安装的实例。除非你已创建名为 `dci-<instance.id>-config-mount-` 加 16 位小写十六进制字符的带版本副本，否则请将该值留空。
- **升级前，请从 `extraEnv` 中移除 `DC_POD_UID`、event-management 的 `DC_REPLAY_WRITER_ROLLOUT` 和 notification-management 的 `DC_NOTIFICATION_ROLLOUT`。** chart 会自行设置这些变量；若发布配置设置了其中任何一个，渲染将失败并指出该条目。
:::

## 滚动升级 {#rolling-upgrades}

每升级一个版本，为集群运行一次 `dcctl install`，再为每个实例分别运行 `dcctl upgrade`。请逐个次版本升级。使用 `--allow-skipped-minor` 跳过次版本的做法不受支持。

**[从 v1.18 升级到 v2.0](#v200-before-upgrade) 时，请安排停服。**

1. 请将每个实例升级到指定的 v1.18 版本。先升级到 v2.0，才能继续升级到后续 v2 版本。
2. 若存储版本从 `v1beta1` 切换到了 `v1`，请用 v1.18 的 `dcctl` 运行 `dcctl instances rewrite-storage --kube-context "<context>"`。请确认有重写完成的证明，或有记录表明存储从一开始就使用 `v1`。
3. 用 v1.18 的 `dcctl` 将 `functionalAreas.user-management.unscopedClientCredentials` 设为 `enforce`。等所有实例的每个 user-management 副本和其他服务都完成更新，再运行 v2.0 的 `dcctl install`。
4. 逐个实例查看停服计划。按提示确认，或传入 `--accept-major-pause`。

:::warning 计划停服
API 和控制台将不可用。重试前请检查中断的写入。
只有到达代理有限容量的捕获存储的发布消息才可能保留。缓冲区满或代理领导者切换都可能导致已确认的消息丢失。MQTT QoS 0 尽力交付。新连接和重连都可能失败。
停服期间不接收也不存储 HTTP 接入数据和 LoRaWAN webhook。停服期间不会缓冲 LwM2M、外部 MQTT 或 Sparkplug 消息。
:::

同一主版本内滚动升级时，请为以下中断做好准备。
如果逐个更新 Pod，拥有多个副本的功能区可以继续提供服务。
通知管理服务会先停止所有旧 Pod，再启动新 Pod。即使有多个副本，通知投递和通知 API 也会在这段时间暂停。

下文记录另外五种例外：
持久接入切换仍是普通升级，但有可见副作用；**`v0.9.0`、`v0.10.0` 和任何由
`v0.16.0` 或更早版本构建的实例完全无法直接升级**；
以及 **`v0.19.0` 中事件存储超过 4,000,000 条尚未压缩行**，
或某张表超过 500 个 chunk 且无法移除最旧事件的情况，参见[检查行数](https://github.com/devicechain-io/devicechain/blob/v0.19.0/docs/docs/deployment/releases-and-upgrades.md#v0190-row-count)。
运行前检查目标版本的发布说明：

```bash
dcctl install local --compact --version "<new-version>"
dcctl upgrade local devicechain --version "<new-version>"
```

两条命令都请使用目标版本的 `dcctl`。如果集群的安装版本较旧，`dcctl upgrade` 会拒绝执行。请沿用最初安装集群时的设置，例如 `--ha` 或 `--compact`。集群上有实例运行时，它会拒绝更改这些模式，但允许重新加载 `max_wal_size`；参见[重新运行安装](./bootstrap.md#re-running-install)。

在已有集群上，两条命令都会检查集群中的 Instance CRD，运行 `dcctl upgrade --dry-run` 时也会检查。v1 安装程序将存储版本从 `v1beta1` 切换到 `v1` 前，要求提供针对该 CRD 的 UID、经过验证的控制平面快照回执。如果规划之后声明中的镜像仓库、镜像版本、配置档或额外功能区发生变化，请检查这一变更，并基于当前声明重新运行升级。

:::note 已测量的内容
升级曾在本地集群上手动演练：一个以 `--ha` 安装的实例在 MQTT 流量持续运行时被原地升级（四台设备以 QoS 1 发布，合计每秒 20 条消息，`infrastructure.nats.mqttFailClosed` 保持默认的关闭状态），其代理滚动两次，设备在每次滚动后重新连接。在一次演练中，代理已确认的每条消息之后仍被保存（11,009 条中的 11,009 条）。在另一次演练中，11,262 条已确认消息中丢失了 11 条，全部发生在某台代理服务器重启、MQTT 捕获流更换主节点期间。`mqttFailClosed` 关闭时，无论流量大小，每次代理滚动都应预期出现一个类似的短暂丢失窗口；见 [MQTT：平台代理](../reference/transport-matrix.md#mqtt--the-platform-broker)。这些演练是手动进行的。发布前的自动检查还会验证升级前启动的批量变更能否在升级后完成。

尚未在生产规模的集群上、持续生产负载下测量过升级，因此 DeviceChain 不承诺不中断的升级。单副本功能区和通知管理服务更新时，请为短暂中断做好准备。每台代理服务器重启时也会短暂中断。未使用 `--ha` 时，唯一的代理服务器会重启，期间代理不可用。在断开连接期间发送数据的设备必须重试。
:::

一次发布中的服务镜像、chart、Operator 和 `dcctl` 使用同一版本。
两个命令按组件归属分工：

**`dcctl install` 更新集群。**Operator 的命名空间、CRD、RBAC 和控制器，
从 `dcctl` 内嵌的清单应用。它不属于 Helm chart，chart 内的内容无法更新它。
会应用整个渲染后的清单流，而非只改控制器镜像，因为里面包含 CRD：
若 Schema 停留在实例初次 bootstrap 的版本，会无声丢弃后续发布新增的字段。
此命令也更新集群其他共享前置组件，参见[安装集群](./bootstrap.md#install)。

**`dcctl upgrade` 更新一个实例。** 如果你更改告警路由，它还会将新路由发布到集群中的所有实例。它会更新目标实例的以下内容。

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
升级仍会单独检查安装记录。安装中断后，记录可能仍显示正在安装。请先完成 `dcctl install` 再升级。

**升级还会检查上次完成安装的版本。** Operator 的定义可以在多个发布之间保持不变而控制器已经变化，所以仅检查 Operator 无法发现 `dcctl install` 被跳过。因此 `dcctl upgrade` 还会读取集群中的安装记录（其中记有最后一次完成 `dcctl install` 的 `dcctl` 版本），并在以下情况**拒绝**：该版本早于执行升级的 `dcctl`、某次安装已开始但未完成，或集群没有可用的记录。拒绝信息会指出需要先运行的 install 命令，且不会更改任何内容。在已安装的版本上再次运行升级不会被拒绝，由更新版本的 `dcctl` 安装的集群也不会。没有发布版本号的开发构建会跳过这项比较。从本发布起，用更新的补丁版本 `dcctl` 执行普通的 `dcctl upgrade` 也需要先运行 `dcctl install`。

两条命令都请使用目标版本的 `dcctl`。两者都会拒绝通过 `--version` 指定其他发布版本，即使用的是镜像仓库也一样，因为 chart 和基础设施配置都随该二进制文件发布。安装记录标明实际运行的二进制文件版本。**即使使用旧版工具也会拒绝降级**。请升级到修复版本，或用当前的 `dcctl` 恢复备份。省略 `--version` 时，升级使用声明中的版本。如果声明的版本更新，或从 v1.16 起升级会把固定的发行镜像换成标签，命令都会拒绝执行（参见 [v1.16.0](#v1160-before-upgrade)）。这两项检查都无法跳过。对于 v2，即使省略 `--version`，目标版本和镜像仓库也必须与 `dcctl` 内置的发布清单一致。

你可以先给任一命令加上 `--dry-run` 查看变更。请核对 `dcctl upgrade` 显示的上下文。如果 `--kube-context` 与实例记录冲突，升级会被拒绝。记录无法读取时，请显式指定上下文。两者都没有时，命令会推测上下文为 `kind-<instance>`。

:::warning 先升级平台，再升级边缘代理
使用[网关上行](./edge-services.md#gateway-identity)的边缘代理在网关命名空间中发布。如果平台的 `event-sources` 不认识该命名空间，并且开启了 `infrastructure.nats.mqttFailClosed`，它会在消息代理处确认这些消息然后丢弃，而代理这一侧看不出任何迹象。请先完成集群和每个实例的升级（`event-sources` 与 `device-management` 的每个副本，以及消息代理的授权），再重启任何使用该上行的版本的代理。消息代理尚未升级的代理无法订阅其通知，也不会报告其上行已连接。
:::

:::tip 升级沿用的凭据
`dcctl upgrade` 保留实例当前使用的数据库所有者密码、代理的证书颁发机构和各项独立登录凭据、跨服务密钥、密钥存储根密钥，
以及在集群部署它们时，监控仪表盘管理员密码和集群内备份存储凭据。
升级也可能创建数据库账号、代理登录凭据和密钥，并停用代理的共用登录凭据。

这经过验证，而非只是声明：对运行中实例升级前后，比较所有这些凭据的摘要，
唯一变化是每个服务、控制台和 Operator 的镜像标签。
:::

:::warning 升级不能用于轮换凭据
升级会保留根密钥。你可以提供新文件来替换 LwM2M 密钥和 Sparkplug 密码。部分凭据仍没有受支持的轮换流程。
:::

:::note 更新版本，不改变实例形态
profile、拓扑和启用的功能区来自实例自身声明，即 `dcctl bootstrap` 在集群记录的内容，而非这里输入的标志。
改变实例*是什么*是另一个问题，答案也不同：例如提高副本数不会重新复制按旧副本数创建的消息流。要为运行中的实例添加功能领域，使用 [`dcctl enable-area`](./bootstrap.md#enable-area)，它会将该领域记录在声明中。

服务自行执行数据库迁移。升级可以创建数据库角色并调整连接数上限。JetStream 和事件存储沿用现有卷大小。
:::

### 运维人员的调优会被保留 {#upgrade-tuning}

升级不会改变实例的形态，但会保留你为它设置的调优。传给 `dcctl bootstrap --values` 或 `dcctl upgrade --values` 的 values 文件会记录在实例上，后续升级会沿用它，直到你用新的 `--values` 文件替换它；`--reset-values` 可将其移除。参见[调优实例](./tuning-an-instance.md)。

MQTT 故障关闭确认也以同样方式保留：`dcctl bootstrap` 或 `dcctl upgrade` 上的 `--mqtt-fail-closed` 会记录在实例上，省略该参数的升级会保留已记录的值，无论开启还是关闭。参见 [fail-closed MQTT](./observability.md#mqtt-fail-closed)。

### 已配置的凭据会被保留 {#upgrade-provisioned-credentials}

你通过文件交给 `dcctl` 的凭据，即 [LwM2M 预共享密钥](./edge-services.md#lwm2m-identities)和 [Sparkplug 代理密码](./edge-services.md#sparkplug-sources)，保存在 `dcctl` 自己写入、位于 Helm 发布之外的 Secret 中。升级会沿用这些凭据，除非你替换或撤销它们。升级时也会从 Helm 值中读取旧密钥。早期版本配置了 LwM2M 密钥的实例，其第一次升级会在发布变更之前把密钥迁移到专属 Secret；Helm 历史记录中更早的版本仍保存着旧的值，因此如果这对你有影响，请在升级后轮换密钥。`dcctl` 会保留 `lwm2m-ingest` 的 `config.security.identities`、`sparkplug-ingest` 的 `config.sources` 和两者允许的 `extraEnv` 条目。请把其他设置放进通过 `--values` 传入的[值文件](./tuning-an-instance.md)。移除密钥（撤销时则是整个 Secret）要等到发布成功之后，因此失败的升级不会让仍在运行的 Pod 在容器重启时缺少它所读取的密钥；如果发布成功而只有这一步清理失败，`dcctl` 会给出警告并附上完成它的命令。

### 升级会应用哪些基础设施 {#upgrade-infrastructure}

更新服务前，`dcctl upgrade` 应用实例 OpenTofu 配置，即 `dcctl bootstrap` 构建实例时使用的配置。
其中包含实例 NATS 服务器和事件存储：数据库镜像、设置、放置位置，以及备份和归档配置。
升级先计划并打印变化；`--dry-run` 打印计划后停止。
与 bootstrap 一样，需要 `PATH` 中有 `tofu`。
准备配置时会向 provider 注册表或你的镜像索取 provider；dry run 也会在用于计划的本地工作目录中这样做。

升级按上述规则沿用凭据，JetStream 卷和事件存储卷保持原大小。
新版本为新实例使用不同大小时，升级会说明；自行扩容参见[事件存储卷](./bootstrap.md#event-store-volume)。
事件存储保留归档路径；恢复过的存储也保留其恢复来源归档。

以下检查会阻止应用基础设施计划。生成计划时，`dcctl` 可能已更新本地文件。

- **计划因缺少状态而要重建代理或事件存储的 Helm release。** 配置状态位于初次 bootstrap 机器的 `~/.devicechain/instances/<instance>/`。
  在该机器升级，或先复制此目录。里面含凭据，应保持私有，权限为 `0700`。
- **计划会删除或替换受管资源**，例如代理或事件存储。
  替换 `terraform_data` 只会重新执行检查。拒绝信息会指出资源。对应版本的发布说明会解释如何迁移。
  检查针对配置管理的资源；删除资源内部对象会表现为该资源的变更。
- **计划会缩短事件存储恢复窗口，或不再声明某个分析读取用户**，而升级读取的内容没有声明这些设置。
  这些值是手动设置的，直接应用会清理备份，或让读取用户密码失去管理。
  按下文声明后重新升级。
- **计划会关闭事件存储备份。**任何声明都无法绕过：`dcctl` 根据集群安装方式决定备份是否开启。
  `--skip-infrastructure` 可跳过对事件存储应用计划，限制见下文。
- **开始前代理或事件存储不健康**，例如服务器未就绪，或存储正在故障转移。先恢复它。
  代理上次更新中断时，如果各服务器配置的修订版本不一致，只有重新应用配置才能改变目标设置。升级会在计划中说明这一情况，应用配置并等待更新完成。所有服务器配置相同却缺少一台时，升级仍会拒绝执行。若你为扩容移除了 StatefulSet，请等待卷扩容完成并确认现有服务器已就绪。升级会重建 StatefulSet，即使这时还缺少服务器。
- **计划同时改变事件存储镜像和设置**，且存储不止一个实例；数据库 Operator 拒绝这种操作。
  拒绝会说明应按什么顺序应用。

`--skip-infrastructure` 会跳过用 OpenTofu 更新代理和事件存储的步骤。证书续签仍会执行，可能重启代理。如果已对外开放 MQTT，请去掉此选项，或先用 `--mqtt-exposure none` 关闭访问。

**你自行设置的配置值。**与 bootstrap 一样，升级使用 `dcctl` 的值应用配置。
声明在实例状态旁 `~/.devicechain/instances/<instance>/infra/instance/` 中的
`terraform.tfvars` 或 `*.auto.tfvars`，或 `TF_VAR_<name>` 环境变量中的值会保留：
每次 `dcctl` apply 时 OpenTofu 都读取它们。手动通过 `-var` 传入的值不会保留。
运维人员通过此方式设置的值包括 `backup_retention_tsdb`、`timescale_analytics_readers`
（参见 [SQL 和 BI 访问](../guides/sql-and-bi-access.md)），以及代理的
`nats_cpu_request`、`nats_memory_request`、`nats_memory_limit`。
升级若降低代理请求或限制，会在计划中打印警告。

这只适用于 `dcctl` 自身不传入的变量，因为命令行 `-var` 会覆盖这些文件和 `TF_VAR_`。
以下是 `dcctl` 根据不同条件传入的参数示例。

- **使用 `--compact` 安装的实例**：代理的 `nats_cpu_request`、`nats_memory_request` 和卷大小。
  在 `terraform.tfvars` 中设置这些请求对 compact 实例无效。如果你没有指定这些值，规模预设可以提供这两项请求和 `nats_memory_limit`。
- **根据集群设置**，禁用备份时传入 `enable_database_backups=false`，指定快照类时传入 `backup_snapshot_class`，每次应用都传入数据库节点放置设置。请通过 `dcctl install` 修改这些设置，不要在此文件中修改。

升级警告和拒绝会说明某值属于哪种情况。

运行中实例会看到：

- **NATS 服务器设置变化时重启。**`--ha` 下逐个重启，每个 Ready 后下一个才停止。
  没有 `--ha` 时单服务器重启，期间代理不可用，通常约一分钟。
  服务和设备自行重连，期间发布被拒绝。
  节点无法容纳服务器新请求时，会停在 `Pending`：`--ha` 下其他两个仍服务，
  非 HA 下代理一直**停机**，直到有空间；升级最多 15 分钟后失败并说明原因。
- **设备认证回调改为加密，其密钥也随之移动。**过去设备密码会以明文经过代理，任何监听的服务都能读到。
  启用认证时，`dcctl upgrade` 会创建名为 `dci-<实例>-callout` 的 Secret，保存回调的签名种子和新的加密种子，
  只有 `device-management` 通过环境变量读取这两个种子。实例配置只保留公钥部分。加密尚未启用时，升级分两步应用代理，
  以便设备持续连接：先把服务滚动到既能读取加密请求、也能读取未加密请求的响应方，然后才重新应用代理并开启加密。
  第二步是 NATS 服务器的又一次滚动重启。连接在被重启服务器上的设备会自行重连，`--ha` 下在数秒内完成；
  没有 `--ha` 时代理照常不可用约一分钟。若第二步失败，设备仍可连接，再次运行 `dcctl upgrade` 即可完成。
- **所有人需要重新登录一次，登录状态迁入独立账户。**刷新令牌、OAuth 授权码、单点登录记录和登录限流计数，
  过去都放在所有服务共用的 NATS 账户里，任何服务凭据都能读取它们，或把它们复制到自己的流中。
  `dcctl upgrade` 将登录密码保存在名为 `dci-<实例>-identity` 的 Secret 中，
  只通过 `DC_NATS_IDENTITY_PASSWORD` 向 `user-management` 提供密码。代理新增一个独立的 `IDENTITY` 账户，只有该凭据能进入，
  与另一个账户不共享任何内容。旧的存储桶会被**删除，而不是复制**：其中的令牌曾可被所有服务读取，
  迁移只会让这种暴露继续存在。升级前的所有会话都会结束，人们需要在控制台和仪表板重新登录，
  MCP 和 OAuth 客户端需要重新授权。已签发的访问令牌在到期前仍然有效，默认 15 分钟。
  在 `user-management` 滚动更新期间，到达仍运行旧版本 Pod 的登录或令牌刷新可能在几秒内报错，重试即可成功。
  不会有任何静默丢失：`user-management` 首次启动时会记录它删除的存储桶，`dcctl upgrade` 结束时也会说明。
  代理为添加该账户重启一次，`--ha` 下逐个服务器重启。如果实例声明该账户存在而密码缺失，
  `user-management` 会拒绝启动，而不是退回共用账户。
- **代理登录凭据各有自己的权限。** 此前所有服务都用同一个共用登录凭据连接消息代理，因此任何 Pod 都可以出示、任何一次配置泄露都会暴露所有服务的凭据。
  启用认证后，`dcctl upgrade` 为使用代理的功能区、管理任务和重放分别创建登录凭据，保存在各自的 `dci-<实例>-nats-<principal>` Secret 中。`mcp`、`ai-inference` 和 `automation` 无需代理登录凭据。重放使用 `event-replay` 和 `event-replay-resolver`。
  每个登录凭据只被限定在其功能区所使用的范围内：它写入的流、读取时使用的消费者（名称精确指定，因此一个功能区无法改写、领取或确认另一个功能区的消息）、它打开的键值存储桶，以及它自己的答复主题。登录凭据不再能向其他功能区的流发布消息、写入其他功能区的缓存，或订阅其他功能区的答复。这些授权由服务所受检查的同一份声明生成，因此不会落后于服务的实际行为。共用凭据在本次升级中保留在新凭据旁边，权限与以往相同，因此尚未重启的服务仍能连接；只要配置中还保留共用凭据，能读取它的 Pod 就能使用它。**此时仍无法防范已被攻破的服务。** 请再次运行 `dcctl upgrade`，不要加 `--skip-infrastructure`。上次操作必须以 `Ready` 结束，所有凭据 Secret 和代理用户必须已存在，当前 Helm release 还必须包含代理管理 Job。只有满足这些条件，升级才会从代理和实例配置中移除共用凭据，代理再重启一次，结束时的摘要会说明执行了哪个阶段（或为什么没有停用）。新实例从不拥有共用凭据。停用之后不支持回滚到更早的版本：请重新运行较新版本的 `dcctl upgrade`。另有两项授权有意更宽：event-sources 保留对代理 MQTT 存储的更新权限，user-management 可以在所有流中清除已删除租户的数据，但 event-sources 用来保证已确认消息持久性的那些消费者除外。不使用 dcctl 运行 Chart 并自带消息代理的安装，可以用 `dcctl broker permissions` 打印同样的授权。
  代理为添加这些用户重启一次，`--ha` 下逐个服务器重启。如果实例声明这些凭据存在而某个功能区缺少自己的那一个，该功能区会拒绝启动，而不是退回共用凭据。
  已有的凭据永不替换：升级只创建缺失的。
- **流和存储桶现在由一个管理登录凭据在服务滚动之前创建。**流的配置决定了消息以哪个主题存储，因此让每个服务自行创建和修改它所使用的流，意味着其中任何一个都可以改造某个流来捕获或伪造消息。Chart 现在会在每次安装和升级之前运行一个作业 `<实例>-broker-admin`（Helm 的 pre-install 和 pre-upgrade 钩子）。它使用任何 Deployment 都不挂载的代理管理登录凭据，做的是过去每个服务在启动时各自做的事：创建缺失的对象，把已有对象的主题、去重窗口、丢弃策略恢复为声明的值，检查降低容量上限是否安全，并按需增加副本数；对于旧版本以不同保留策略创建的那一个捕获流，则等待它的读取方把积压读完，再按声明重新创建。这一等待可能需要几分钟。其他服务会在启动时逐一检查自己打开的每个流和存储桶是否与其版本的声明一致，缺失或不一致时拒绝启动，并指明是哪个流、哪里不同。如果作业失败，升级会在任何服务滚动之前失败，`dcctl upgrade` 会打印作业的日志；上一版本的服务继续运行。`dcctl broker reconcile <实例>` 会再次运行同一个作业，这也是恢复被手工删除的流或存储桶的办法。功能区登录凭据的管理权限有限。event-sources 管理代理自带的 MQTT 存储，user-management 可以删除旧的登录存储桶副本，还会在专用账户中管理登录存储桶。event-processing 对 resolved-events 流的重放（重启后的追赶、实时缺口填补和规则预览）现在按序列号读取该流，不会在代理上创建任何消费者，因此没有任何功能区对消息流上其他功能区的消费者拥有权利；管理作业会为此打开该流的直接读取。随之有两处行为变化。缓存存储桶的存活时间固定为五分钟，因为现在由作业创建它们，不再向每个服务询问；device-management 的缓存存活时间设置只限制副本在自己内存中保留条目的时间。在实例配置中调高的副本数会在作业运行时（即下一次升级）生效，而不是在每次 Pod 重启时。上一版本的 Pod 如果在代理更新之后、作业运行之前重启，在尝试重新配置某个流时会被拒绝；向前升级后即可启动。不使用 dcctl 运行 Chart 的安装需要在第一次安装前准备好命名空间和管理登录凭据的 Secret，因为作业在 Chart 创建任何对象之前运行；它可以用 `brokerAdmin.enabled=false` 关闭该作业，并用 `dc-broker-admin` 镜像自行创建流和存储桶。
- **事件存储 Pod 变化时重启**，例如新镜像或放置位置。仅设置变化无需重启，直接重新加载。
  `--ha` 下先重启备用实例，再把主角色切换过去。
  没有 `--ha` 时唯一实例重启，回来前 event-management 无法存储事件。
  事件在 `resolved-events` 流中等待。写入服务检测到存储中断时，会等存储恢复响应后再确认消息。其他可重试的错误仍有投递次数上限。
- **两者可能同时重启。**它们一起应用，升级等待两者健康后才更新服务。

改变事件存储镜像的发布，现在通过这一步到达已有实例：它们会重启到新镜像。
对应发布说明会列出其他要求。

#### 代理的领导权会被重新均衡 {#upgrade-broker-leadership}

滚动重启代理服务器后，最后重启的那台不领导任何流或消费者，其余服务器领导全部；在实测负载下，这使发布确认延迟增加了约一倍。服务更新后，如果代理 Pod 有变化或无法核实其身份，`dcctl` 会请求符合条件的流和消费者的领导者把领导权交给一个已同步的副本，并打印每台服务器在前后各领导多少。移动逐个进行，每次都等新的领导者同步后再进行下一个。已经向设备确认过的设备数据所在的流被刻意排除在重新均衡之外：代理自带的 MQTT 流、设备采集流，以及摄入服务写入的所有流。这些流上的领导者变更曾丢失已告知设备“安全”的消息，任何延迟收益都不值得，也没有包含它们的选项；它们在代理下次滚动后仍可能不均衡。该步骤有时间上限且尽力而为：无法完成时只给出警告，升级仍然成功。`dcctl broker rebalance "<instance>"` 可按需运行同一步骤，用于以其他方式重启过的代理。均衡前，`dcctl` 会尝试让 `resolved-events` 的领导者避开领导设备采集流、入站流或 `$MQTT_msgs` 的服务器。摘要的末尾会写出这些流由谁领导：已解析事件的流显示为 “separated”；当没有任何已同步的副本位于空闲服务器时显示 “SHARED”（服务器数量少于这类流、空闲服务器上没有它的副本，例如五台服务器配三个副本，或副本落后）；移动失败或被跳过时显示 “NOT CONFIRMED”。设备采集流、入站流和 `$MQTT_msgs` 的领导者固定不动。即使重启后，它们也可能继续共用服务器，摘要会注明这一点。

### 升级还检查什么 {#upgrade-checks}

升级同时检查两件事，因为版本升级可靠地发生在运行实例上，而日历并不保证执行检查。

**代理证书。**消息代理使用有效期一年的证书，由 `dcctl` 在 bootstrap 时创建并保存在集群的 CA 签发。
升级会在证书的最后 30 天内，或证书不再覆盖代理互连所用的名称或外部 MQTT 主机名（`--mqtt-host`）时重新签发。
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
重建实例才能生成新的 CA 和证书。若证书缺少必需的 MQTT 主机名，且无法使用签发证书的 CA，升级会停止。请恢复签发 CA，或用 `--mqtt-exposure none` 关闭 MQTT 对外访问后重试。

**根密钥托管。** 版本升级结束时，`dcctl` 会比较托管文件头中的指纹和运行中根密钥的指纹。这一步**无需口令**。请提供口令，以便验证文件能否打开并恢复这把密钥。

| 检查结果 | 行为 |
|---|---|
| 指纹匹配 | 保留文件，并报告密钥验证成功、未提供口令或打开失败。如果失败，请检查口令，或把文件移到别处后加上 `--escrow-passphrase-file` 重试 |
| 指纹对应**另一把**密钥 | 明确警告。它通常属于同名旧实例；从它恢复会得到无法读取自身密钥的集群 |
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
要在滚动升级期间持续提供服务，请为支持多副本的功能区设置 `replicas: 2` 或更多。即使只有一个副本，默认的 `RollingUpdate` 也会先启动新 Pod，再停止旧 Pod。若先停止旧 Pod，请预留中断时间。可全局设置 `--set replicas=2`，或按功能区设置 `functionalAreas.<area>.replicas`。
上述四个功能区是例外：`mcp`、`sparkplug-ingest` 和 `lwm2m-ingest` 在任何策略下都拒绝多副本；
`event-processing` 允许增加副本作为热备，并须同时设置 `strategy: RollingUpdate`，否则渲染失败并说明原因。
如果使用全局设置，请单独配置每个已启用且只允许单副本的功能区。默认开启的 `podDisruptionBudget.enabled` 为多副本功能区生成 `PodDisruptionBudget`。默认值 `maxUnavailable: 1` 会限制节点排空期间的自愿驱逐。

速率上限由各副本独立执行，所以两个 `event-sources`、`outbound-connectors` 或 `ai-inference` 副本，
最多可接受租户上限的两倍。参见[治理](../concepts/governance.md#per-replica)。
:::

### 事件在代理上的编码格式 {#event-wire-format}

事件通常先以原样进入 `inbound-events`，匹配设备后进入 `resolved-events`。代理捕获的 MQTT 事件还会先经过 `device-events-capture`。实例配置中的 `infrastructure.messaging.wireFormat` 决定这些消息的编码方式。

| 取值 | 编码 |
| --- | --- |
| `compact` | **自 `v0.24.0` 起为默认值。** 每个时间以纳秒计数表示，每个设备凭据的封印以二进制表示。每条消息约小三分之一，即每个事件占用更少的代理磁盘、网络和保留容量。 |
| `legacy` | 每个时间以文本表示，每个封印以文本形式表示，与 `v0.22.0` 及更早版本写入的字节完全相同。`v0.23.0` 默认写入此格式。 |

空字符串会选择 `compact`。其他未知值（包括 `Compact`）都会被拒绝，服务不会启动，日志会指出该键。请在挂载的配置中设置它，与[日志级别](./observability.md#the-log-level)放在一起。`dcctl` 的值文件允许设置信封开关，但不接受 `wireFormat`。

- **自 `v0.23.0` 起的每个版本都能读取两种格式。** 升级前以 `legacy` 形式写入的消息仍保留在流中，照常读取，包括对检测规则在升级前开始的时间窗口所做的回放预览。
- **请经由 `v0.23.0` 升级，不要从 `v0.22.0` 或更早版本直接升级。** `v0.22.0` 及更早版本只能读取 `legacy`：这些版本上的服务会丢弃 `compact` 消息，或将其作为失败消息搁置，因此从这些版本直接滚动升级到写入 `compact` 的版本，会丢失新旧 Pod 同时运行期间写入的事件。请先将每个实例升级到 `v0.23.0`，等所有 Pod 都运行该版本后，再升级到之后的版本。使用 chart 安装时，也可以在升级期间设置 `legacy`，待所有 Pod 都完成滚动后再移除。`dcctl` 没有设置它的选项。
- **回滚到 `v0.23.0`** 在编码格式方面无需任何操作：它能读取之后版本写入的 `compact` 消息。
- **回滚到 `v0.22.0` 或更早版本**前，需要先设置 `legacy`，并等消费者处理完流中所有 `compact` 消息。

### 事件信封 {#event-envelopes}

事件信封把同一租户的多个事件放进 resolved-events 流（对于原样接收的事件则是 inbound-events 流）中的一条消息，而不是每个事件一条消息，从而减少代理为每个事件所做的工作。它由两个设置控制，**两者默认都关闭**：`infrastructure.messaging.envelopes.resolved`（device-management 把已解析的事件写成信封）和 `infrastructure.messaging.envelopes.inbound`（event-sources 把入站事件写成信封，最多等待 `inboundLingerMillis` 毫秒，默认 5，最大 10，以等待繁忙租户的第二个事件）。在值文件的 `instance.config.infrastructure.messaging.envelopes` 下设置，参见[调优实例](./tuning-an-instance.md)。读取不是开关：自 `v1.1.0` 起，无论设置如何，所有服务都同样读取信封和单事件消息；设置只决定服务是否写入信封。下面的每条规则对其中任一个以及两者同时适用。

- **何时可以安全开启。** 实例的每个 Pod 都运行 `v1.1.0` 或更高版本之后，而不是之前。较早版本的 Pod 无法读取信封，会将其作为失败消息搁置，其中的事件对该 Pod 而言即告丢失。请先升级，等所有 Pod 都完成滚动，再设置该值。
- **检测引擎如何处理重复。** 在少数情况下（例如重试期间确认丢失），同一个事件会两次进入流。事件存储和设备状态本来就能吸收这种情况。任一开关开启时，检测引擎还会记住约过去十分钟代理时间（平台自身的重新投递跨度）内它已应用的每个事件的标识，跳过第二份副本，并在 `devicechain_eventprocessing_detect_duplicate_events_skipped_total` 上计数。如果该计数持续增长，说明检测引擎不断收到重复事件。请先检查重试和重新投递，再判断是否重复存储。两个开关都关闭时，检测引擎不保存这份记忆。标识与事件存储使用的相同，因此同一设备在同一纳秒的两次完全相同的读数，在两处都只计一次。
- **开销。** 在约每秒 20,000 个事件时，内存保存约 1,200 万个标识，约 540 MB（外推值），仅在检测主节点上（备节点接任时才构建）。实测在每秒 6,000 个事件时增加约 190 MB，在每秒 12,000 个事件时增加约 300 MB，每个标识约 45 至 55 字节；在每秒 5,000 个事件时预计约 150 MB。开关开启时，请按[服务规格](./bootstrap.md#service-sizing)中的说明为 `event-processing` 配置内存。超过约每秒 25,000 个事件时会触发上限，保存的时间不足十分钟（每秒 100,000 个事件时约 2.7 分钟）。重启或更换主节点后，检测引擎会先重新读取流中最近十分钟的内容再继续，因此在繁忙的流上这一步耗时更长；它记录在 `devicechain_eventprocessing_detect_guard_prime_seconds` 和 `devicechain_eventprocessing_detect_guard_prime_events_total` 上，而 `devicechain_eventprocessing_detect_guard_prime_partial_total` 统计流已无法回溯那么远的次数。
- **不覆盖的情况。** 每次收到副本都会刷新事件的记忆时间。如果记录过期或缓存因容量不足而将其移除，之后收到的副本就可能让计数规则或窗口规则重复计数。例如，重新创建入站消费者并从头投递时就可能发生这种情况。
- **关闭。** 将两个开关都设为 `false` 即可关闭重复检测。流中已有的信封会保留到过期或被消费，并仍会被读取。
- **迁移到低于 `v1.1.0` 的版本。** `dcctl upgrade` 会拒绝降级。从支持信封的版本迁移到低于 `v1.1.0` 的版本或未知目标时，还会检查信封。标签相同时跳过这项检查。开启任一开关时，`dcctl` 会记录这次操作。两个开关都关闭后，它会记录各流的最新消息位置。如果任一开关仍开启、无法检查流，或在任一流最早的一条消息或最新的 256 条消息中发现信封，检查就会拒绝继续。抽样可能漏掉中间的信封，包括在 `dcctl` 之外写入的信封。如果有启用记录，关闭时的位置记录缺失或无法读取，或仍有消息的位置小于或等于记录的位置，也会阻止迁移。请在当前版本再次运行 `dcctl upgrade` 补记缺失的位置。等两个流都排空或消息过期。`--allow-envelope-downgrade` 只会跳过信封检查并给出警告。**旧版服务会将信封标记为失败，该服务会丢失其中的事件。**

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

`dcctl` 现在把本地状态保存在 `~/.devicechain/instances/<instance>/` 下。较早版本保存在 `~/.devicechain/<instance>/`，新的 `dcctl` 不会读取、列出或删除它，所以 `destroy` 会根据实例名推断集群，并且需要 `--without-state`。实例删除后，请自行删除旧目录（`rm -rf ~/.devicechain/"<instance>"`；其中以明文保存基础设施状态），并且不要动 `~/.devicechain/escrow/`。默认托管文件是其中的 `<instance>-rootkey.escrow`。请同时保留自定义路径的托管文件。根密钥仍可打开该实例的数据库备份（参见[灾难恢复](./disaster-recovery.md#after-destroy)）。

:::caution 先导出：重建丢弃数据
[销毁保护](#data-durability)只保护普通 helm 操作，不保护有意 destroy。
有需要的遥测、设备定义或仪表盘，开始前导出。
:::

使用会记录声明的版本后，请按[升级步骤](#rolling-upgrades)操作，包括[从 v1.18 到 v2.0 的检查和停服](#v200-before-upgrade)。

## 近期版本 {#recent-releases}

最近三条发布线的完整说明按从新到旧排列。同一发布线内，补丁版本的说明位于其所修补版本的说明之前。

### v2.3.0 — 开发中 {#v230-upgrade}

这些说明针对开发中的版本，会持续补充直到发布。

#### 升级到 v2.3.0 前 {#v230-before-upgrade}

#### v2.3.0 新增内容 {#v230-whats-new}

### v2.2.0 — 建筑平面图、结果意图试运行与可复用的告警规则 {#v220-upgrade}

#### 升级到 v2.2.0 前 {#v220-before-upgrade}

- **智能体提交的告警提议（预览）需要重新提交。** 确认或清除告警的提议现在会指明预览时的那一次具体告警。如果告警在最终批准之前发生变化（再次触发、被确认或清除，或者另一条规则也触发了它或不再触发它），提议将被拒绝，不会更改任何告警。升级前待批准的提议没有指明具体的告警，批准时会被拒绝：请在升级后让智能体重新预览并提交。升级完成之前，请暂停批准告警提议。
- **先备份两个数据库、根密钥托管文件和你的 values 文件。** 如果实例版本低于 v2.1.0，请先按[升级步骤升到 v2.1.0](#v210-before-upgrade)。使用 v2.2 的 `dcctl`，按原安装设置[为每个集群运行一次 `dcctl install`](#rolling-upgrades)。然后为每个实例运行 `dcctl upgrade`。本次为滚动升级，无需计划停机。
- **v2.1 与 v2.2 的 Pod 同时运行期间，少量请求可能失败一次。** v2.2 会向现有表添加列。v2.1 的 Pod 在其每个数据库连接上，首次重复查询这类表时可能失败，并返回 `cached plan must not change result type`（SQLSTATE `0A000`），之后即恢复正常。可能受影响的操作：
  - 设置或删除设备配置文件声明为配置的共享属性（例如 `setEntityAttribute`）：更改不会保存；
  - 读取设备的配置或其修订版本（`deviceConfiguration`、`deviceConfigurationRevisions`）；
  - 读取或发布设备配置文件（`deviceProfiles`、`publishDeviceProfile`）；
  - 读取设备的最后已知位置（`latestLocation`、`latestLocations`）。

  已保存的数据不会丢失，重试请求即可。
- **重复计数器的标签。** 启用事件信封后，`jetstream_publish_duplicates_total` 现在将重复的信封计入发起它的 `writer`，即 `capture` 或 `resolution`。此前，`capture` 的部分重复被计入 `resolution`。请检查按这些标签筛选的面板或告警。新旧 Pod 并行运行期间，两种计数方式会同时出现。
- **提供商控制台（预览）。** 使用 v2.2.0 的 `dcctl fleet-manager provider upgrade` 从 v2.1.0 升级。两个数据库的迁移记录和运行时权限都必须与 v2.1.0 完全一致。升级期间登录会暂停。如果你使用的是 v2.0.0，请先用 v2.1.0 的 `dcctl` 升级到 v2.1.0。
- **等所有 Pod 都运行 v2.2 后，再启用新的预览功能。** 运行 `dcctl upgrade --values` 时，请在 [values 文件](./tuning-an-instance.md#changing)中保留已有设置。
- **[三维区域](./tuning-an-instance.md#tunable)。** 请等到所有 Pod 都运行 v2.2，且所有恢复工具都支持三维区域。然后单独升级一次，启用 `zones3dPreview.enabled`。
- **[通过网关下发配置](./tuning-an-instance.md#tunable)。** 将所有参与的边缘代理升级到 v2.2。确认消息代理上每个流副本有 128 MiB 可用空间（使用 `--compact` 时为 16 MiB）。单独升级一次以启用 `gatewayConfigPreview.enabled`。然后在边缘代理上设置 `childConfiguration` 并重启这些代理。如果升级时使用了 `--skip-infrastructure`，请先执行一次不带该选项的升级，使消息代理具有所需的权限。
- **[计算指标的时间窗口平均值](../user-guide/calculated-metrics.md#time-window-averages)。** 为消息代理额外预留最多 1 GiB 的磁盘空间。单独升级一次以启用 `liveAveragesPreview.enabled`。`dcctl upgrade` 会检查所有 Pod 是否都运行 v2.2，以及消息代理是否有足够的空间。
- **[自动化包](../user-guide/setting-up-a-solution.md#import)。** 滚动升级完成后，将 `automationPackagesPreview.enabled` 设为 `true`。
- **[结果意图](./automation-area.md#enable)。** 如果尚未启用自动化区域，请先启用：只有 `full` 部署配置会安装该区域，其他情况请用 `dcctl enable-area` 添加。等所有 automation 和 device-management Pod 都运行 v2.2 后，先启用 `intentExecutionPreview.enabled`，再单独升级一次以启用 `outcomeIntentsPreview.enabled`。每个租户还需[允许审核](../guides/intents.md#intent-promotion-review)。本版本仅支持试运行和审核。
- **[建筑平面图](../user-guide/buildings.md#enable)。** 先为楼层图片准备好实例的对象存储。单独升级一次，同时启用 `fleetSnapshotScalePreview.enabled` 和 `buildingsPreview.enabled`。等所有 device-management Pod 都完成替换。
  - 请用 v2.2 的 `dcctl` 恢复备份。只有当所有读取端和恢复工具都能读取多楼层平面图时，才启用 `buildingsPreview.v2Writes` 支持多楼层。之后再启用 `buildingsPreview.v3Writes` 以保存带设备的平面图。每一步都要单独升级。若要使用房间告警，请先启用三维区域 `zones3dPreview.enabled`，再启用房间围栏 `buildingsPreview.roomFences`。
  - **[单独备份楼层图片](./disaster-recovery.md#object-store-backup)。** 在备份数据库之前暂停编辑建筑。随后备份对象存储。等复制完成后再恢复编辑。
  - 关闭 `v3Writes` 或三维区域之前或同时，请关闭 `roomFences`。已有的房间告警仍会触发。关闭 `v3Writes` 后，仍可查看已发布的带设备平面图，但无法保存或发布带设备的平面图。关闭 `buildingsPreview.enabled` 会隐藏所有平面图，数据仍保留。要停止房间告警，请从规则中移除地理围栏并发布配置文件。关闭 `v2Writes` 后，系统会拒绝新的多楼层写入，已保存的平面图仍可读取。

#### v2.2.0 新增内容 {#v220-whats-new}

- **自动化包（预览）。** `exportAutomationPackage` 将已发布设备配置文件中的告警规则写入一个文件；`planAutomationPackage` 显示该文件会为另一个配置文件添加什么，并给出每条未被阻止的告警的测试结果；`applyAutomationPackageRule` 将一条经过审核的规则添加到该配置文件的草稿。该配置文件必须要求审批，草稿的批准和发布仍是独立的步骤。默认关闭：待所有 Pod 都运行本版本后，将 `automationPackagesPreview.enabled` 设为 `true`。
- **在控制台中导出和导入告警规则（预览）。** 启用自动化包后，设备配置文件的每个已发布版本都提供**导出告警规则**，**设置解决方案**则提供**从文件导入**：对应读数，将每条规则在此处的作用与已有规则并列查看，然后逐条添加到草稿。请参阅[从文件导入告警规则](../user-guide/setting-up-a-solution.md#import)。
- **计算指标中的时间窗口平均值（预览）。** 公式可以计算某个测量数值在最近 1 分钟到 24 小时内的平均值，例如 `window.avg(temp, "15m")`。公式编辑器中的**时间平均值…** 会为你写好公式，你也可以在那里用设备已存储的读数试用。在 API 中，`windowEstimate` 说明这些数值，`historyOnly` 标记可以试用但不能发布的指标。

  **发布默认关闭。** 在运维人员启用 `liveAveragesPreview.enabled` 之前，这样的配置文件只能保存为草稿，`dcctl product apply` 会在写入任何内容之前拒绝发布；`--no-publish` 会保存草稿。启用该设置后，窗口完整时按时到达的有效读数会产生新的平均值。窗口内的迟到读数可能影响后续平均值，窗口外的迟到读数会被忽略，已存储的平均值保持不变。若因达到上限而挤出读数，系统会暂停输出平均值，直到该读数离开窗口。告警会立即使用它；图表、历史记录和最新值可能滞后约 10 秒。一个窗口最多容纳 1,024 次上报，公式编辑器会显示上限和你的租户的用量。规则预览和变更审阅也会根据历史记录计算窗口平均值。
- **在 v2.2 中，你可以编写、试运行和审核结果意图（预览版），但这些意图还不能控制设备。** 结果意图为一台设备的一项读数设定目标范围。试运行会显示，为了让读数保持在范围内，需要如何逐步调整一项设置。即使审核通过，系统也会拒绝所有启动请求。
  - **设备限制。** 设备配置文件的维护者为这项设置指定范围、步长和等待时间。发布时，系统会根据配置文件的指标和配置键检查这些限制，并将其固定在该版本中。`dcctl product` 文件包含这些限制。在控制台中，这些限制在**结果意图限制**选项卡中设置；保存只会更新草稿。关闭预览功能后仍可查看已保存的限制，选项卡会说明无法保存的原因。声明限制不会授予更改设备的权限。
  - **试运行读数。** 发布后即开始试运行，设备上的设置不会改变。试运行只计入设备使用自己的登录信息、证书或凭据以自身身份发送的读数。通过网关、集成、Sparkplug 或 LwM2M 发来的读数不计入。更换设备的物理单元后，通过普通 MQTT 登录发送的读数也不再计入。
  - **运维 → 结果意图** 列出已发布的意图、各自的状态和试运行进度。创建时，请选择一台设备和目标范围。你需要已发布且带有结果意图限制的设备配置文件、仅包含该设备的已发布分组，以及包含该设置的设备当前配置。控制台会根据配置文件中的限制补全规则，并在发布前显示检查结果。
  - 打开意图即可查看限制、各个版本、试运行的决定及原因。页面会提示试运行还缺少什么。你可以在这里申请审核或停用意图。
  - **审核。** 每个租户默认关闭审核。要启用审核，拥有租户范围 `intent:actuation-policy` 权限的人员需调用 `setIntentActuationPolicy(enabled: true)`。参见[审核已发布的意图](../guides/intents.md#intent-promotion-review)。试运行满 24 小时且证据充分后，如果你在整个租户内拥有 `intent:write` 和 `device:read` 权限，就可以申请审核。
  - **审批收件箱。** 独立审核人根据你申请审核时保存的证据批准或拒绝申请。他们需要拥有 `intent:read`、`device:read`、`device:write` 和 `fleet:operate` 权限，并在近期完成第二因素验证。拥有租户范围 `intent:write` 权限的人员可以随时撤回审核，即使预览功能已关闭。如果撤回时返回 `WITHDRAWAL_UNCONFIRMED`，说明 automation 已撤回审核：请再次撤回，以获得 device-management 的确认。
- **建筑平面图（预览）。** **组织 → 区域 → 建筑**以图纸形式显示建筑的各个楼层，包括其中的设备、读数和活动告警。你在楼层的 PNG 或 JPEG 图片上绘制房间，按版本发布平面图，将较早的版本复制回草稿，并在平面图上放置设备。除平面图外，还有两种 3D 视图：分层堆叠的所有楼层，或带墙体的建筑。仅限部分客户的成员可以通过地址打开建筑，并且只能看到属于自己的房间和设备。已发布的建筑无法删除。已发布的平面图还可以在所有视图中显示泵、风机、阀门、储罐和管道，以及由读数得出的状态；`publishedBuilding` 通过 `equipment` 和 `pipes` 返回它们。查看它们的位置需要安装位置读取权限；保存包含机械设备的平面图有单独的开关，默认关闭。该功能默认关闭，需要运维人员通过一次独立升级启用 `buildingsPreview.enabled` 和 `fleetSnapshotScalePreview.enabled`；多个楼层还需要 `buildingsPreview.v2Writes`。参见[建筑](../user-guide/buildings.md)。
  - **在仪表板上显示建筑（预览）。** 新的**建筑**组件显示建筑的房间及其设备、读数和告警。仪表板只保存标题和建筑的 ID，每位查看者只能看到自己有权查看的房间和设备。它显示当前状态，包含它的仪表板无法创建公开链接。参见[在仪表板上显示建筑](../user-guide/buildings.md#dashboard)。
  - **建筑中的上报位置（预览）。** `buildingReportedPositions` 将最多 100 个设备最近上报的位置对应到调用者可见的房间。只有当位置同时包含 `elevation` 和 `verticalAccuracy`，且该误差范围完全落在某个楼层内时，才会给出楼层。
  - **上报高度的误差。** `Location` 事件现在可以携带 `verticalAccuracy`，即 `elevation` 的误差（米）。`latestLocations` 会返回该值，位置历史不保存它。它是 0 到 99999999 之间的字符串；其他任何值视为未上报，位置照常保存。参见[位置](../guides/connecting-a-device.md#location)。
  - **房间告警（预览）。** 检测规则可以在设备进入或离开已发布建筑平面图中的房间时触发告警。在建筑的编辑器中，选择房间旁的**用于规则**，该房间就会获得一个随平面图而变的地理围栏；更改此类房间的平面图只有在有人确认新形状之后才会发布。此功能默认关闭：在所有 Pod 都运行此版本后，由运维人员通过一次独立升级启用 `buildingsPreview.roomFences`，它还需要 `buildingsPreview.v3Writes` 和 `zones3dPreview.enabled`。参见[房间告警](../user-guide/buildings.md#room-alarms)。
  - **房间围栏（预览）。** 启用建筑平面图时，即使关闭房间围栏或三维区域功能，仍可列出、检查和停用已有的房间围栏；关闭带有机械设备的平面图后也可停用。拥有整个租户建筑读取权限的用户可在围栏上查看所属建筑、房间和楼层。
- **在控制台中绘制三维区域（预览，默认关闭）。** 升级所有 Pod 和恢复工具后，通过一次单独升级启用 `zones3dPreview.enabled`。可在局部坐标系中以米为单位绘制仅用于告警的棱柱和走廊，也可输入坐标，包括每个航点的高度。保存前，拥有租户全局 `device:write` 和 `location:read` 权限的用户本人须查看即将保存的形状，并用最近验证过的第二因素确认。其他客户端可使用 `reviewZone`。关闭预览后仍可评估和删除区域，并保留历史记录。
- **本地停留时间网格和热力图（预览）。** 拥有租户全局 `location:read` 权限的成员可以通过 `localDwellGrid` 查询最多 8 台设备在最长 24 小时内的停留情况。结果包括指定高度范围内每个方格的估算设备秒数、覆盖率和按原因列出的未计入时间。启用默认关闭的 `zones3dPreview.enabled` 后，地理围栏页面会显示热力图。表格只列出有计入时间的方格。
- **通过边缘网关下发配置（预览）。** 位于边缘网关后面的设备可以通过该网关接收配置并上报配置结果。该功能默认关闭；启用方法见[升级前](#v220-before-upgrade)。如果在代理上关闭 `childConfiguration`，其设备的上报仍会在代理上等待：每台设备最多 9 条，总共最多 576 条，超出时先丢弃最旧的。重新开启后，代理会读取其余上报，但与其仍持有的下发记录不再匹配的状态会被丢弃，例如在该次下发过期之后发布的状态。长时间中断后，请让每台设备重新发送 `sync`，并上报当前修订版本的状态。
  - **经网关下发配置所需的 JetStream 存储。** `gatewayConfigPreview.enabled` 会新增 `gateway-desired` 流，它为每个副本预留一个 Cold 流的空间（默认 128 MiB，使用 `--compact` 时为 16 MiB）。该设置关闭时不会创建此流，代理所需的存储与 v2.1 相同。启用之前，请检查代理卷的大小。按每秒 10,000 个事件和 15 分钟的缓冲时间计算，最小卷容量从 22Gi 增至 23Gi，启用 MQTT 故障关闭模式时从 25Gi 增至 26Gi。再次关闭后，该流及其预留会保留。
- **两个 npm 入口点（预览）。** `@devicechain/widgets/scada` 按照与仪表板组件相同的规则，把读数转换为工艺符号的状态。`@devicechain/widget-sdk/thresholds` 确定某个值所在的严重级别区间。两者都不需要 React。参见 [npm 包](../reference/npm-packages.md)。
- **现在可以用鼠标选到“添加组件”菜单中的每个组件。** 在仪表板编辑器中，该菜单此前会超出屏幕下边缘且无法滚动。现在菜单始终位于屏幕内，可用鼠标滚轮或触摸滚动。控制台中的其他长菜单也是如此。
- **单点登录后可直接打开仪表板链接。** 在仪表板应用中，通过单点登录进入时，仪表板链接会显示“unauthenticated”错误，需要手动加载仪表板。现在会直接打开。
- **数值卡片在手机上显示完整数字。** 使用自动标题时，较矮的卡片可能会隐藏设备副标题，给数字和单位留出空间，桌面端也一样。仪表板上的设备选择器下边缘不再被截断。
- **仪表板上的长名称和长列表不再把内容挤到无法访问的位置。** 在按设备类型分组的告警表中，标签页很多时会在标签栏内滚动，告警内容仍然可见。在设备群表格中，很长的设备名称会换行，而不会遮挡读数。在仪表板编辑器中，很长的布局问题列表会在自身区域内滚动，而不会挤掉预览。在仪表板查看器中，当您属于多个租户时，可以滚动到第一个租户。
- **在控制台中全页打开仪表板时**，焦点落在仪表板上，首个组件的提示框不会自动弹出。在电脑和手机上滚动到底部时，最后一行会完整显示在“退出全页”按钮上方。
- **演示仪表板。** 在名为 `campus` 的 `campuspulse` 演示中运行 `dcctl sim run campus`，在流向图中查看总水表与八座楼的用水量，在热力图中比较各楼一天中各时段的平均用水流量。在名为 `site` 的 `sitepulse` 演示中运行 `dcctl sim run site --play-devices`，在新的“Haul truck”仪表板上回放一辆矿用卡车的行驶路线。
- **当登录人员或其权限发生变化时，控制台会清除之前显示的内容。** 当你在一个浏览器标签页中退出登录，
  或其他人在该标签页中登录时，你的其他标签页会立即结束会话并显示登录页面。当你的角色、权限或可查看的客户范围
  发生变化时，页面会按新的权限重新读取，页面上未保存的内容会丢失。普通的会话续期会保留你的页面和未保存的内容。
  客户端软件包新增了 `viewerKey(claims)`，你自己构建的应用也可以这样做。
- **读数现在显示 °C，而不是代码 Cel。** 指标可以用标准代码表示单位。设备页面、告警列表、命令表单以及从设备配置新建的仪表板，现在会把常见代码显示为常用符号，例如 °C、°F、m² 和 m³。手动填写在组件中的单位保持原样，因此显示 Cel 的旧卡片需要修改其单位后才会变化。
- **控制台中的长内容现在可以完整阅读和访问。** 选择器和下拉列表会让很长的名称和 ID 换行，而不再截断或超出手机屏幕。很长的确认对话框可以滚动，因此在桌面端也能点到按钮。饼图图例可以滚动。搜索面板会显示所选结果的完整 ID；很长的错误信息、属性值、分组选择器和导入值在表格中完整显示。
- **在控制台中快速从一个下拉列表切换到下一个时，下拉列表不再自行关闭。** 在繁忙的设备上，在一个可搜索下拉列表中选择后立即点击下一个，第二个列表可能会随即关闭。在菜单或普通列表中选择后也会出现同样的问题。较长的菜单现在也会与屏幕边缘保持少量间距。
- **被拒绝的变更审阅会说明原因。** 当控制台无法用您输入的内容运行变更审阅时，现在还会显示服务器给出的原因，例如比较时间窗口必须至少在两分钟前结束。
- **设备导入的失败行文件不包含访问令牌。** 密码此前就不会写入该文件。导入修正后的文件之前，请从你自己的来源重新补上访问令牌。
- **窄屏上的 ID 掩码。** 在手机或较窄的窗口中，**管理员控制台 > 设置** 下的每个掩码现在将实体类型和掩码分别显示在单独的行上。此前，掩码输入框被挤压得看不到其中的文字。
- **控制台中更多文字改用“ID”。** 关于 ID 掩码、未知层级和未确认的命令批次的提示不再把记录的 ID 称为令牌。
- **保存后仍打开的地理围栏表单会从已保存的记录重新开始。** 以前，在同一次访问中改回原值时，该值看起来没有变化，因此不会被发送。所有类型的地理围栏都受此影响。
- **在提供商控制台中从实例更改页面返回。** 实例更改页面上的返回链接现在会打开该实例。此前，该链接会打开项目选择页面。
- **使用 `uplink.retireOn: accept` 的边缘代理发送积压事件时不再停滞。** 在 v2.1 中，如果租户超出接入上限而平台拒绝了某台设备的事件，代理仍会全速发送，并在 30 秒后重新发送每个被拒绝的事件，因此一台繁忙的设备可能拖慢其他设备。现在代理只对该设备降低发送速度，并随着其事件被接受而重新加快。等待答复时，代理也不再在内存中保留完整的事件。代理会重试发送被拒绝的事件。磁盘队列满时，仍会先丢弃最早的事件。无需更改配置。使用默认值 `puback` 的代理与以前一样工作。
- **释放磁盘空间后，边缘代理会自动恢复。** 如果无法保存事件，代理会断开本地设备的连接，报告健康检查失败并统计未能保存的事件数。恢复后，代理会自动继续转发已保存的事件。设备需要重新连接。
- **对助手提议的答复更清楚（预览）。** 被拒绝的 `propose_intent` 不再透露组中有多少台设备：`targetCount` 为 0。如果影响要在提交时才确定，试运行的审核卡片会说明这一点。请参阅[视图](../concepts/mcp.md#views)。
- **执行中的意图会说明它因实例开关而停下（预览）。** 实例关闭意图执行期间，已启动意图的 `waitingCode` 现在为 `INTENT_EXECUTION_OFF`；此前会保留上一个原因。请参阅[为什么没有动作](../guides/intents.md#acting-intents-waiting)。
- **长时间没有上报的设备，其事件列表只读取该设备自己的事件。** 以前，查询一段时间没有发送数据的设备时，可能会读取该租户所有更新的事件，并且随着租户数据增长而变慢。返回的事件及其顺序不变。同时按客户、区域或资产筛选的列表，以及仅能访问部分客户的成员所读取的列表，读取方式与以前相同。没有架构变更。
- **清理租户期间发送更新。** 如果清理工作占用了发送更新所需的锁，平台最多尝试四次。如果仍无法获得锁，平台会记录警告，更新可能仍需等到设备重新连接后才能发送。
- **安装完成后的登录地址现在包含端口。** 如果本地集群在 80 或 443 以外的端口上发布 HTTP 或 HTTPS，`dcctl bootstrap`
  最后一行给出的地址会缺少端口。现在它打印的地址与上方 Console 一行相同。
- **本地 CPU 检查现在会说明完整规格安装实际请求的资源。** 完整规格安装请求约 6.4 个 CPU，因此当 Docker 有 4 到 6 个 CPU 时，
  不带 `--compact` 的 `dcctl install local` 现在会发出警告（此前直接通过），因为 Pod 可能一直处于 Pending。完整规格安装需要
  Docker 至少有 7 个 CPU；少于 4 个会像以前一样被拒绝。`--compact` 现在按 2 个 CPU 检查。

### v2.1.0 — 分阶段推出固件、统一的审批页面，以及功能更丰富的仪表板 {#v210-upgrade}

#### 升级到 v2.1.0 前 {#v210-before-upgrade}

- **使用 v2.1 自带的 `dcctl` 从 v2.0.0 升级。** 请先备份两个数据库、根密钥托管文件和 values 文件。然后为集群运行一次 `dcctl install`，再为每个实例运行 `dcctl upgrade`，并使用安装集群时的设置。此次升级为滚动升级，不需要升级到 v2.0 时的计划停机。运行 v1.18 的实例必须先升级到 v2.0.0；`dcctl` 会拒绝跳过该版本。参见[滚动升级](#rolling-upgrades)。
- **请在所有 Pod 都运行 v2.1 之后再使用新功能。** 预览设置、分阶段或按计划的固件推出、经由网关的命令，以及针对批量变更的代理策略，都要求所有 Pod 运行新版本。下面的条目说明旧版 Pod 对每项功能的处理方式。
- **v2.0 与 v2.1 的 Pod 同时运行期间，少量请求可能失败一次。** v2.1 会向现有表添加列。v2.0 的 Pod 在其每个数据库连接上，首次重复查询这类表时可能失败，日志中会出现 `cached plan must not change result type`（SQLSTATE `0A000`），之后即恢复正常。数据不会丢失，重试请求即可。恰好在此时更新证书的设备可能会被拒绝，并收到 *Not authorized*；请确认你的设备在收到该应答后会重试，任何一次消息代理（broker）重启之后也需要如此。
- **请在升级完成后再创建分阶段或按计划的固件推出。** 在 v2.0 的 Pod 仍在运行期间，当设备查询自己的更新时，它可能会给出不含维护窗口的应答，设备随后可能在窗口之外安装。v2.0 的 Pod 还可能把带有开始时间或维护窗口的推出显示为负的设备上限。最后一个 v2.0 Pod 退出后，数字即恢复正确。
- **列出批量变更或意图的代理策略。** 使用 `tools.bulkChanges` 或 `tools.intents` 的代理策略以新格式 `v1alpha2` 存储。请在升级完成后再发布这样的策略：v2.0 的 pod 不认识该格式，在被替换之前会关闭该租户的代理操作。现有策略保持原有格式，两种类型都不允许。
- **先升级平台，再升级边缘代理。** v2.1 边缘代理会向平台报告自身状态。较早的平台不认识该报告，会把每一条记录为失败消息。如果必须先升级某个代理，请在其配置中设置 `status.disabled`，直到平台升级完成。
- **经由边缘代理的命令：请先完成升级。** 请等到所有 `command-delivery` Pod 都运行 v2.1 之后，再依赖经由网关的命令：只要还有 v2.0 的 Pod 在运行，它就可能取走发往网关后设备的命令，该命令不会到达设备，并以 `TIMEOUT` 结束，结果为 `UNKNOWN`。如果升级时使用了 `--skip-infrastructure`，且各服务使用各自的消息代理（broker）登录账户，则消息代理仍缺少这些命令所需的权限，命令将得不到应答。请先去掉该选项重新运行升级，再使用这些命令。
- **计算指标默认开启。** 未设置**每个配置文件的计算指标数**（`calculatedMetricsPerProfile`）的套餐等级，现在允许每个
  配置文件发布 8 个，而不是 0 个。设为 `0` 的套餐等级保持关闭，已设置具体数量的套餐等级保持原值。在有人发布含公式的
  配置文件之前，不会计算或存储任何内容；之后每个计算指标会为其适用的每次读数多存储一项测量值，请据此规划事件存储容量。
  若要保持关闭，请在升级前将该套餐等级的值设为 `0`。
- **规则健康状态遵循 `location:read`。** 对于读取位置的规则，其触发时间和次数现在只对同时拥有 `location:read` 的调用方显示，与其告警和实时检测一致。对其他人，`ruleHealth` 返回 null，触发次数为 0，并由 `message` 说明已隐藏。
- **`sslMode: verify-ca` 现在可能会检查数据库服务器的主机名。** 当连接没有根证书文件时，PostgreSQL
  驱动过去会接受任何受公共信任的证书，而不论其签发给哪个名称。现在它还要求该名称与所连接的主机一致。如果你以
  这种方式使用 `verify-ca`，请确认服务器证书包含该主机名。
- **CSV 导出文件使用新的列名。** 设备列表导出文件的表头现在使用 `ID` 和类型 ID，不再使用令牌；告警和命令批次的导出文件也使用 `ID`。设备导入可以识别两种表头。如果有脚本按表头读取这类文件，请相应调整。
- **AI 的回答可以更长。** 仅当你运行 AI 服务时才需要关注。单次回答的默认上限从 2,048 个 token 提高到 8,192 个，因为先思考再回答的模型也会占用同一额度。如果你自己的模型服务器接受的上限更低，请在 values 文件中设置 `functionalAreas.ai-inference.config.maxOutputTokens`，并通过 `dcctl upgrade --values` 传入。
- **提供方控制台权限。** 升级后，在你授予 `management:authorize`、`operations:request` 和 `operations:approve` 之前，任何人都无法从控制台更改实例。对 `POST /instances/{id}/operations` 的请求现在需要 `operations:request`，而不是 `adoption:plan`。
- **自行运行 舰队提供方时所需的数据库授权。** 此版本在 Fleet 数据库中新增多张表，用于在控制台中请求的更改和已采集的用量。对于由 `dcctl` 安装的提供方，`dcctl` 会应用相应授权。如果你自行管理数据库登录账户，请按以下顺序操作：先运行迁移，再应用新授权，最后再启动新版提供方 API 和控制台。缺少这些授权时，新版本无法启动。授权见[舰队 chart 说明](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api)。如果独立运行的集群观察者使用自己的登录账户，则还需要应用[提供方设置说明](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider)中的授权。如果提供方的数据库登录账户不是表的所有者，还需要其所管理的每个项目的纳管密钥。
- **读取已采集用量的权限。** 升级不会向任何人授予新的 `usage:read` 权限，提供方现有的管理员也不例外。默认情况下，只有新安装的提供方的首位管理员会获得该权限。要授予该权限，请使用 [`dcctl fleet-manager provider grant`](../reference/dcctl.md#dcctl-fleet-manager-provider-grant) 并指定 `--permission usage:read`。内置账户还需要其当前化身（incarnation），可由 `dcctl fleet-manager provider resolve` 输出。这两个命令所需的标志参见[跨实例用量](./kubernetes-operator.md#provider-usage)。

#### v2.1.0 新增内容 {#v210-whats-new}

- **一次性设置一类新设备（预览）。**“设备”下的**设置解决方案**从模板（冷库、设备详情或告警监视）开始，以草稿形式创建设备配置文件、设备类型、告警和仪表板。你可以修改不合适的内容，查看每个告警在限值两侧的测试结果，并批准将要创建的确切内容。中断的设置可以稍后完成，不会重复创建任何内容。如果已安装 AI 服务并允许该租户使用，你还可以用自己的话描述设备，由 AI 起草同一份表单供你检查。参见[设置解决方案](../user-guide/setting-up-a-solution.md)。
- **在控制台中分阶段推出固件，且不再需要运维人员启用。** 控制台中的**新建推出**现在可以先更新一个金丝雀组，再逐步扩大设备比例，阶段之间可要求批准，并可在失败率过高时暂停。`createUpdateRollout` 中的批次现在可以用 `groupToken` 指定一个金丝雀组，而不必列出其中的设备。实例设置 `infrastructure.updateManagement.rolloutSafety` 不再起作用，已弃用，但仍会被接受。参见[分阶段](../concepts/over-the-air-updates.md#stages)。
- **固件推出的开始时间和维护窗口。** 推出可以等到某个开始时间，并且只在每周的开放时段内进行，可排除节假日，时区可以统一，也可以按每台设备自己的时区（设备或其所在区域的 `timezone` 属性）。可在控制台的**新建推出**或 `createUpdateRollout` 中设置。窗口关闭时正在下载的设备会完成下载，并等到下次打开再安装。分配消息用两个新字段 `opensAt` 和 `closesAt` 携带窗口，设备必须遵守：忽略它们的设备会在校验完镜像后立即安装。安装之前，设备在 `sync` 中带上 `syncId` 提问，并等待重复该值的分配。拒绝未知字段的设备（例如 v2.0 的参考设备）会拒绝该更新。没有窗口的分配和 sync 不变。参见[开始时间和维护窗口](../concepts/over-the-air-updates.md#rollout-windows)。
- **以批量变更的形式向多台设备发送命令（预览）。** 对最多 10,000 台设备预览、启动、暂停、恢复和中止同一条命令，并查看每台设备的结果。结果未知的命令绝不会再次发送，已发送的命令无法撤销。请参阅[向多台设备发送命令](../guides/bulk-changes.md#commands)。
- **按计划通过电子邮件发送仪表板（预览，默认关闭）。** **监控 → 仪表板报告**通过租户的某个 SMTP 渠道把已发布的仪表板发送给租户成员，每天最多一次。邮件涵盖显示单台设备的最新值卡片、仪表和时序图表，并列出未包含的组件。邮件显示每个序列的最低值、平均值和最高值，以及与上一周期相比的变化，并附带含图表的 PDF。该页面还可以向你发送测试邮件、暂停报告、在 90 天内显示每份报告的收件情况以及未收到的原因，并允许每位收件人自行停止接收。报告按其所有者在发送时拥有的权限读取，并且只发送给当时可以查看整个租户的人员。若要启用，运维人员需在 values 文件的 `functionalAreas.notification-management.boardReports.tenants` 中列出该租户，然后运行 `dcctl upgrade`。请向设置报告的人员授予新权限 `report:write`；只有拥有 `*` 的角色已经具备它。请参阅[仪表板报告](../user-guide/board-reports.md)。
- **通过 API 使用仪表板报告（预览）。** 通知 API 提供 `saveBoardReport`、`boardReport`、`boardReports`、`pauseBoardReport`、`deleteBoardReport`、`setBoardReportDelivery`、`testBoardReport` 和 `boardReportRuns`。在运维人员允许该租户之前，保存会被拒绝并返回 `BOARD_REPORTS_DISABLED`。如果邮件服务器拒收报告，系统会在大约一小时内重试；延迟超过 12 小时的报告不会发送。PDF 可以绘制拉丁文、希腊文、西里尔文和中文；如果报告包含其他字符（例如阿拉伯文或韩文），则不附带 PDF 发送，并在邮件中说明。升级会创建一个新的 Secret `dci-<instance>-mint-board-report`，只有 notification-management 和 user-management 会读取它。
- **仪表板新增相关性图表。** 新组件以一个测量项对照另一个测量项绘制：可以是一台设备在时间范围内的变化，也可以是多台设备的最新读数。它会说明每个点的两个数值在时间上如何配对、有多少没有配对，并可以表格形式查看。较旧版本的仪表板查看端会将其显示为不受支持的组件，公开链接也不能包含它。
- **仪表板新增设备群热力图。** 新组件为锚点、设备组、设备类型或客户中的每台设备绘制一行，每个时间桶一列，并按一个测量项着色。它最多显示 50 台设备，会说明有多少设备未显示，并可用键盘查看。较旧版本的仪表板查看端会将其显示为不受支持的组件，公开链接也不能包含它。
- **仪表板新增流向图。** 新组件显示一个总量在时间范围内的去向：总表、其下各分表，以及它们未能说明的量（单独成为一条流）。它可以累加用量、每小时速率或累计总量，标出缺少读数的表计，说明各组成部分何时超过上级，并可以表格形式查看。较旧版本的仪表板查看端会将其显示为不受支持的组件，公开链接也不能包含它。
- **图表可与过去几天对比。** 只有一个测量项的时间序列图可以用阴影显示过去 2 到 7 天同一时刻从最低值到最高值的范围，并说明该范围来自多少天。这是对比，不是预测，也不会触发告警。该选项默认关闭；公开链接和较旧版本的仪表板查看端会显示不带阴影的图表。
- **仪表板地图支持轨迹回放。** 绑定到单台设备的地图可以绘制该设备在仪表板时间范围内走过的路线，并提供播放控件，也可以跳到任意时刻。标记只停在设备上报过的位置，设备静默的时段路线会断开。该选项默认关闭；较旧版本的仪表板查看端会显示不带路线的地图。
- **仪表板图表备注（预览）。** 现在可以在仪表板的某个时刻或某段时间上固定简短备注，例如“已更换水泵”，可针对整个仪表板或某一台设备。在时序图表上开启 **标记备注**即可绘制，选择图表下方的 **添加备注**即可编写。请参阅[图表备注](../concepts/dashboards.md#chart-notes)。
- **平面图标记立即显示读数。** 图片组件上的标记现在首先显示设备最后存储的读数。此前，在设备发送下一次读数之前，标记一直显示“暂无数据”。存储的读数可能较旧，标记的工具提示会说明它是多久以前的。
- **分享的仪表板按自己的时间范围打开。** 新建的公开链接不再总是显示最近 1 小时，而是在最近 1 小时、6 小时和 24 小时中，选用能覆盖仪表板时间范围的最短一项。更长的范围会显示最近 24 小时。对于在此更新前分享的仪表板，请创建新的链接。
- **对比图表显示指标名称。** 图例使用设备配置文件中的指标名称，例如“水流量”；只有指标没有名称时才显示其键。
- **统一的审批收件箱（预览）。** **监控 → 审批**现在列出等待你批准的事项，最早到期的在前：AI 智能体针对告警、设备、批量变更和意图提出的请求、自动化变更审阅、发布保护变更、针对一组设备且可以启动的配置、固件或命令批量变更、停在某个阶段的推出，以及意图审阅。你可以在该处审阅并决定每个事项，检查与以前相同。侧边栏会显示等待的数量。必须由他人批准的事项不会列出，例如策略不允许你批准的、由你自己的智能体提出的提案；该提案的页面会说明原因。平台的某个部分没有响应时，页面会指出其名称，因此不会误显示为空。所有智能体提案的列表已移至单独的页面，可以读取提案的成员通过**所有智能体提案**打开。拥有 `agent:admin` 的成员还可以在该页面找到智能体操作开关。指向单个提案的现有链接仍可打开该提案。参见[审批](../user-guide/approvals.md)。
- **查询等待你批准的事项（预览）。** `automationApprovalsWaiting` 返回调用者现在可以批准的自动化变更审阅和发布保护变更。`intentApprovalsWaiting` 返回调用者仍可投票的未结意图激活审阅，最早到期的在前。两者都不返回调用者无权决定的事项，例如调用者自己的请求。`agentApprovalAccess` 现在还会说明调用者是否可以批准自己的代理提出的事项（`mayConfirmOwn`）。
- **控制台中的收藏夹（预览）。** 选择页面、设备或仪表板标题旁的星标即可收藏。**首页**下方的**收藏夹**最多列出 10 项，最新的在最前面。该列表是私有的，属于你在该租户中的成员身份，在任何浏览器中都可使用。升级进行期间，星标可能不显示，列表会说明升级完成后即可使用。
- **控制台的所有页面现在采用一致的操作方式。** 列表以名称显示记录，ID 显示在名称下方；确认提示和消息会写明记录的名称。无法加载的页面或选项卡有**重试**按钮。如果刷新记录失败，表单会停用，因此保存时不会写回旧值。空列表会说明其中应有的内容，并在你有权限时提供创建第一条记录的入口。设置了筛选条件的列表提供清除筛选条件的按钮，已不存在的记录会链接回列表。这适用于设备注册表、仪表板、告警、连接、更新、通知和管理控制台。
- **确认提示不会在其他租户中生效。** 如果租户或登录用户发生变化时确认提示仍未关闭，该提示现在会以“否”关闭。
- **浏览器报告不常见的语言标签时，页面也能打开。** 当语言为 `en-US@posix` 之类的值时，显示日期或数字的页面过去会报错。控制台和仪表板查看器现在使用标签中有效的部分。
- **面向多台设备的操作在导航中有了自己的位置。** 新的 **运维** 分区包含 **批量变更**、**命令批次**、**更新**（制品、更新推出和签名者）、**命令维护窗口** 和 **告警维护**。它们此前位于 **设备** 和 **设置** 下。所有地址保持不变。
- **设备页面从最多十五个选项卡减为六个。** 配置和更新现在是 **命令** 中的部分；连接状态、凭据、发送数据、网关、eSIM 和
  更换是 **连接设置** 中的部分；基本信息、分配和分面是 **详细信息** 中的部分。**事件** 现名为
  **读数和事件**。已保存的选项卡链接会打开对应的部分。
- **此设备为什么没有上报？** 对于离线或从未上报的设备，其页面现在会检查读数经过的路径：是否启用、凭据、连接、被拒绝的事件、
  被丢弃的指标键。检查在第一个问题处停止，并给出解决该问题的链接。
- **创建表单会根据名称自动填入 ID。** 控制台以前称为“令牌”的字段和列表列现在称为“ID”，这样“令牌”就只表示访问令牌之类的机密。ID 会在你输入名称时自动生成，遵循安装环境的模式；如果已被占用，会在末尾加上数字。你仍然可以自己输入。API、`dcctl` 和现有记录都没有变化。
- **每个成员都有自己的页面。** 在 **Members**（成员）页面或客户的 **Users**（用户）选项卡中选择某个成员，会打开一个页面，显示其角色、
  可见范围和可执行的操作，并且该页面的地址可以分享。邀请成员仍在列表旁边打开。
- **“设备”页面的筛选行更短。** 搜索、**状态** 和 **设备类型** 始终可见。预配和 eSIM 筛选条件移到 **更多筛选** 下，按钮上会显示正在使用的
  条件数量。已保存的筛选列表链接仍然有效。每台设备显示名称，并在其下方显示 ID。
- **顶部栏显示你所在的位置。** 它依次显示分区、列表和当前打开的记录，而不再重复页面标题。列表是一个链接，取代了右侧单独的返回链接。在手机上，顶部栏显示返回列表的链接。
- **只显示一次的值采用统一的外观和复制方式。** 预配配置文件的机密、服务账号的密钥、集成的令牌以及邀请链接，旁边都有复制按钮，并明确提示只显示一次。如果浏览器不允许控制台复制，该值会被选中，便于手动复制；邀请链接现在也支持这一方式。
- **租户的登录规则有了自己的选项卡。** 在 **Admin → Tenants → 该租户** 页面上，单点登录和双因素身份验证从选项卡上方移到了 **安全** 选项卡中。任一项为必需时，页面标题处会显示徽章。
- **控制台的小幅修正。** 连接器和 AI 提供商也可以在其详情页中删除。设备凭据显示为访问令牌、MQTT 密码或 X.509 证书，不再显示技术类型。屏幕阅读器只用权限名称来称呼其复选框，随后再读出说明。在手机上，顶部栏中的租户只占一行并显示其名称，列表的名称列保持宽度。侧边栏会滚动到当前页面。系统设置和自注册限制的文字现已翻译为西班牙语、德语和中文。
- **告警维护页面与其他页面的操作方式一致。** 列表显示每个窗口的生效时间，并可按名称选择窗口的覆盖范围，无需输入 ID。
- **为每周维护窗口添加时段时，会接着使用下一天。** **添加时段**会把最后一个时段复制到下一个还没有该时段的日期，而不是再次添加同一个星期六。两个相同的时段会有提示，但仍可保存。
- **窄告警表格中的按钮始终可见。** 滚动其他列时，告警表格组件的“操作”列固定在右侧；组件空间较小时，其按钮上下排列。
- **现在可以用鼠标选到“添加组件”菜单中的每个组件。** 在仪表板编辑器中，该菜单此前会超出屏幕下边缘且无法滚动。现在菜单始终位于屏幕内，可用鼠标滚轮或触摸滚动。控制台中的其他长菜单也是如此。
- **数值卡片在手机上显示完整数字。** 在小卡片上，数值现在优先显示：卡片省略设备名称，并以清晰易读的大小显示数字及其单位。仪表板上的设备选择器下边缘不再被截断。桌面屏幕上的卡片外观不变。
- **仪表板组件提供德语文本。** 控制台或仪表板使用德语时，所有组件中的消息、按钮和表头现在也显示为德语，组件导出文件的列标题也是如此。
- **地图保留轨迹和标记。** 当租户底图在数据之后到达时，地图不再丢失标记、轨迹或缩放位置；地图仍在加载瓦片时，行程轨迹也不会再漏画。
- **`publishedDashboard` 返回仪表板的 `id`（预览）。** 用同一令牌删除后重新创建的仪表板会有不同的 id，因此保存了该 id 的集成可以区分两者。
- **AI 代理可以提议批量变更（预览）。** 通过 MCP 连接的代理可以使用新的 `propose_bulk_change` 工具，对最多 1000 台设备提议一项更改。平台自行规划该更改，由人员在控制台批准这份确切的计划，随后以该人员的身份启动。如果届时有任何差异，则不会启动任何内容。代理永远不能创建或启动批量变更，并且必须先由策略允许此类提议。请参阅[提议批量变更](../concepts/mcp.md#proposing-changes)。
- **AI 代理可以提议意图（预览）。** 在运行自动化区域的实例上，通过 MCP 连接的代理可以使用 `propose_intent` 工具提议新意图。平台检查文档并统计其设备，由人员在控制台批准。随后意图会被创建并在 `SHADOW` 模式下发布，在该模式下它只进行观察。如果设备在此期间发生了变化，则不会创建任何内容。必须先由策略允许此类提议。请参阅[提议意图](../concepts/mcp.md#proposing-an-intent)。
- **在提交之前审核助手的提议（预览）。** 在支持 MCP Apps 的助手中，试运行 `propose_alarm_action` 或 `propose_command` 会显示一张卡片，列出平台检查过的内容：操作、全部目标、命令将发送的值和所需的批准。**Submit for approval** 发送的正是这些内容，无论按多少次都只保存一次；如果更改已不是当时检查的内容，则会被拒绝。**Open in console** 打开由人作决定的页面。批准和拒绝仍只能在控制台中进行。请参阅[视图](../concepts/mcp.md#views)。
- **助手的提议与所检查的内容完全一致（预览）。** 试运行 `propose_alarm_action` 或 `propose_command` 现在会返回 `submit`：用来保存平台所检查内容的确切参数。如果更改已不相同，调用会被拒绝，不保存任何内容。已保存的提议带有 `reviewUrl`，即由人作决定的控制台页面。请参阅[提议操作](../concepts/mcp.md#proposing-actions)。
- **AI 助手中的图表（预览）。** 支持 MCP Apps 的助手现在把 `aggregate_measurements` 的结果显示为图表，标明单位、时间范围和空缺。其他助手仍以文本形式得到相同的答案。请参阅[视图](../concepts/mcp.md#views)。
- **一次提问即可了解设备状况（预览）。** 新的 MCP 工具 `get_device_status` 用一次调用回答：连接状态、最新读数和未关闭的告警。无法读取的部分会被指明，而不会显示为空。请参阅 [MCP](../concepts/mcp.md)。
- **AI 助手中的设备状态卡片（预览）。** 支持 MCP Apps 的助手会把 `get_device_status` 的答案显示为带刷新按钮的卡片，并把根据静默推断的连接状态标明为推断。请参阅[视图](../concepts/mcp.md#views)。
- **说明自身范围的趋势数据。** MCP 工具 `aggregate_measurements` 现在会给出所涵盖的时间范围和间隔，以及每个指标当前的单位，助手无需再猜测。请参阅 [MCP](../concepts/mcp.md)。
- **在 Chrome 和 Edge 中登录助手。** 现在，在授权页面上点击 Allow 或 Deny 后，浏览器会返回请求访问的助手。此前在 Chrome、Edge 及其他基于 Chromium 的浏览器中，页面没有反应。不使用浏览器完成登录的程序收到的重定向与以前相同。
- **AI 草稿会说明出了什么问题。** 现在，草稿会区分以下情况：AI 服务繁忙、AI 服务未正确设置、回答被截断、模型拒绝了描述，以及租户不允许使用 AI。被截断的回答不再被重复请求。
- **对设备执行操作的意图（预览，默认关闭）。** 租户管理员可以允许一个已批准的意图在已审核的设备上更改其配置键。它通过每次最多 50 台设备、至少间隔 15 分钟的批量变更执行，并在失败或未响应的设备过多时自动停止。`stopIntentExecution` 会在更改下一台设备之前将其停止；当自动化区域不再确认批准时，它也会在五分钟内停止。一个批准只能启动意图一次。**仅适用于未强制执行控制保持和声明的租户**；在其他租户中会以 `DESIRED_CONFIGURATION_CLOSED` 拒绝。所有 Pod 都运行此版本后，运维人员通过 `intentExecutionPreview.enabled` 启用它，然后由管理员为租户启用。`activationServed` 现在为 true：此版本可以允许意图执行，但在两者都开启之前没有任何意图可以执行。在两个版本的自动化 Pod 同时运行期间，它们对该字段的回答不同。在使用过激活审阅的租户中，暂停、停用、撤销批准以及发布另一个版本现在会在返回结果之前检查意图是否正在执行；当 device-management 没有响应时，即使该功能处于关闭状态，也可能多花最多五秒。参见[允许一个已批准的意图执行](../guides/intents.md#acting-intents)。
- **可靠地记录控制保留下的批量变更。** 在 SHADOW 模式下，当批量配置变更写入受控制保留覆盖的设备时，日志现在能更可靠地记录控制保留本会拒绝该写入，而不是记录为 `UNKNOWN`。为此，使用控制保留的租户的每一行在写入前最多可能等待 100 毫秒。写入的内容不变。
- **正确记录刚进入保留状态就被拉取的命令。** 在 SHADOW 模式下，如果命令刚因设备离线而变为 `HELD`，设备随即拉取该命令，且该命令受控制保留覆盖，日志现在会记录控制保留本会拒绝该命令。
- **在控制台中查看边缘代理（预览）。** **连接 → 边缘代理**列出每个网关及其代理的版本、最近联系时间、等待中的事件和等待中的命令。`edgeAgents` 查询返回相同内容。参见[控制台中的代理](./edge-services.md#agent-status)。
- **发往边缘代理后设备的命令（预览）。** 发往已分配给网关的设备的命令，现在可以经由其现场的边缘代理。代理离线时命令等待，最多到达设备一次，并且只结束一次。如果平台无法知道命令是否到达，则显示为 `TIMEOUT`，结果为 `UNKNOWN`，绝不显示为未交付。代理尚未报告自己接收命令的网关不受任何影响。请先升级平台，再升级代理，然后在代理配置中设置 `commands.enabled`。以这种方式发送命令的租户不能开启控制声明的强制执行。参见[发往代理后设备的命令](./edge-services.md#agent-commands)。
- **从平台升级边缘代理（预览）。** 边缘代理现在可以把新版本作为其网关设备的签名空中升级来接收；如果新版本没有连接，会重新启动之前的版本。在每个代理上用 `update.enabled` 开启。首次升级到此版本仍需手动进行。参见[从平台升级代理](./edge-services.md#agent-upgrade)。
- **证书续期可以更换密钥（预览）。** 在证书预配配置文件中打开**允许续期时更换设备密钥**后，设备可在一次 MQTT 连接中同时更换证书和私钥，并附上由当前密钥签名的证明。新证书首次连接后，旧证书即失效。默认关闭；参见[使用新密钥续期](../guides/device-x509.md#renewal-new-key)。
- **设备可以使用客户端证书通过 HTTPS 发送事件（预览）。** 一个独立的 HTTPS 地址接受出示已注册证书的设备发送的事件，请求体中无需令牌。在 values 文件的 `eventSources.deviceHttps.secretName` 写入 TLS Secret 名称之前，它保持关闭。该地址要求集群能为 `LoadBalancer` Service 分配地址；否则，`dcctl upgrade` 会等待 10 分钟后失败。已撤销的证书会在大约 10 秒后被拒绝。参见[通过 HTTPS 发送事件](../guides/device-x509.md#https)。
- **LwM2M 设备可以使用客户端证书认证（预览）。** `--lwm2m-identities` 文件的条目可以用 `certificateSha256` 代替预共享密钥，服务会出示 `functionalAreas.lwm2m-ingest.serverCertificateSecret` 所指定的证书。设备证书必须已在 DeviceChain 中注册；撤销后，设备的注册会在下一次 Update 时结束。预共享密钥在同一端口上照常工作。请先完成到 v2.1 的升级，再通过第二次 `dcctl upgrade` 添加证书条目：早期版本的 LwM2M Pod 如果在包含这些条目的配置上重启，将无法启动。参见[使用客户端证书的 LwM2M 设备](./edge-services.md#lwm2m-certificates)。
- **可以自动获取证书吊销列表（预览）。** `setDeviceRevocationListSource` 为信任锚指定一个获取其 CA 吊销列表的地址，默认每小时获取一次。每份列表都接受与上传列表相同的检查。信任锚的第一个来源会使其在没有当前列表时拒绝证书；若要改为放行，请发送 `revocationMode: ENTRIES`。参见[获取 CRL](../concepts/device-certificates.md#crl-fetch)。
- **带高度范围的围栏（预览）。** 围栏可以带有 WGS84 椭球面以上的最低高度和最高高度，`geo.inFence` 会同时检查两者。未报告高度的位置会被跳过并计数，绝不会被视为在围栏外。默认不允许保存此类围栏：待所有 Pod 都运行本版本后，在一次单独的升级中将 `areas3dPreview.enabled` 设为 `true`。请参阅[带高度范围的围栏](../concepts/geofencing.md#height-range)。
- **局部坐标系（预览）。** 局部坐标系为场地提供以米为单位的坐标，每次更改都会产生一个修订版本。请参阅[局部坐标系](../concepts/geofencing.md#local-frames)。
- **长方体围栏（预览）。** 围栏现在可以是局部坐标系中的长方体，`geo.inFence` 会在三个维度上检查它。保存长方体需要与高度范围相同的 `areas3dPreview.enabled` 设置。请参阅[局部坐标系中的长方体](../concepts/geofencing.md#boxes)。
- **穿越门规则（预览）。** 新的检测规则类型可以找出设备何时在两个位置之间穿过一道门（即长方体围栏），以及穿越的方向。此功能需要 `areas3dPreview.enabled` 设置。请参阅[穿越门](../concepts/geofencing.md#gate-crossings)。
- **单圈时间（预览）。** 穿越门规则找到的穿越会保留 90 天：门的**穿越记录**选项卡和新的 `gateCrossings` 查询会列出其时间和速度。时间仅供演示，不是经认证的计时。请参阅[单圈时间](../concepts/geofencing.md#lap-times)。
- **设备路径（预览）。** 新的 `devicePath` 查询返回设备在一段时间内的位置，并可选择以局部坐标系的米数表示。请参阅[读取设备路径](../concepts/geofencing.md#device-path)。
- **可以重放失败事件（预览，默认关闭）。** 修正原因后，可在控制台的**摄取失败**页面或使用 `dcctl events failed replay` 将失败事件写入历史记录。每个事件只存储一次；告警、命令和最后已知状态不会改变。使用 `dcctl upgrade <provider> <instance> --failed-event-replay` 启用，此操作会让 `device-management` 和 `event-management` 停止约 1 到 2 分钟。只有启用之后失败的事件才能重放。来自网关和集成的事件以及连接和断开事件无法重放。请参阅[失败事件重放](../user-guide/ingest-failures.md#replay)。重放开启期间，每个经过解码器的原始载荷会在事件存储中增加一个小行，保留约 80 天。如果实例的配置文档中仍有该设置而重放处于关闭状态，则 `devicechain_eventmanagement_failed_event_replay_unavailable` 和 `devicechain_devicemanagement_failed_event_replay_unavailable` 现在使用 `reason="not_switched_on"`，不再使用 `not_available_in_this_release`。
- **重启期间再次触发的告警是新的告警。** 设备管理服务重启期间，如果告警解除后再次触发，系统可能会将其显示为一次持续的告警，且不再发送新通知。现在系统会分别记录两次告警，并为每次告警发送通知。这仅针对告警。如果读数本身延迟到达规则检测，例如设备管理服务在处理它时停止，则该读数会被存储，但不会单独触发告警。
- **固件批量变更会标明结果未知的情况。** 如果在某一行已交给更新服务、但尚未收到答复时删除了该设备，该行现在以 `AMBIGUOUS` 结束，代码为 `TARGET_ERASED`。此前它以 `SKIPPED` 结束，尽管更新可能已经分配。
- **首条告警规则的审核。** 当设备配置文件的已发布版本没有启用任何规则时，首条告警规则现在可以通过自动化审核；此前无法通过。
- **现在可以用 `dcctl upgrade --values` 更改三项设置。** `fleetMembershipPreview.enabled` 允许执行 `groups.membership` 批量变更（预览）。`delegatedAlarmAckPreview.enabled` 允许客户的成员提出告警确认（预览）。`functionalAreas.dashboard-management.shareLinks.epoch` 使此前签发的所有仪表板分享链接失效，这是恢复备份后要执行的步骤。在你设置之前，两项预览功能保持关闭，纪元保持不变。参见[调优实例](./tuning-an-instance.md)。
- **为提供方发布用量（预览）。** 实例可以发布每个租户已封存的每日用量，供提供方通过 Kubernetes 只读访问权限采集。该功能默认关闭。请在 values 文件中设置 `usageReports.enabled: true`，使用 `dcctl upgrade --values` 应用，并将新的只读 Role 绑定到提供方的身份。参见[让提供方采集用量](./running-as-a-service.md#publishing-usage)。
- **从提供方控制台升级实例（预览）。** 控制台可以升级已纳管的实例，并启用或禁用其功能区域。实例所有者须先通过 `dcctl executor manage` 允许更改，并使用 `dcctl executor run` 执行更改。每项更改都会经过检查，在重新登录后获得批准，并被跟踪到真正结束，即使某个进程中途停止也是如此。请参阅[从提供方控制台更改实例](./kubernetes-operator.md#provider-changes)。
- **跨实例用量（预览）。** 舰队提供方会采集每个已注册且发布用量的实例的已封存每日用量，按实例、租户和月份汇总，在提供方控制台中以图表显示，并支持下载 CSV。缺失的日期会列出，绝不会计为零。读取用量需要新的项目授权 `usage:read`。参见[跨实例用量](./kubernetes-operator.md#provider-usage)。
- **从 v2.0.0 升级提供方控制台（预览）。** `dcctl fleet-manager provider upgrade` 可将 v2.0.0 安装的控制台升级到 v2.1.0。升级期间登录会关闭，账户和项目均会保留。如果升级中断，请再次运行同一命令。如果 dcctl 意外终止，它会先要求你使用 `dcctl instances reclaim` 释放锁。请参阅[舰队管理器](./fleet-manager.md#rerun)。
- **舰队提供方可以纳管 v2.0.0 实例（预览）。** v2.1 提供方可为运行 v2.0.0 的实例创建纳管计划，并继续接受 v2.0.0 提供方签发且未过期的计划。
- **校园演示现在可以跟踪用水。** `campuspulse` 演示新增看板“Alderbank Campus water”。它在校园图上显示八栋楼各自的用水量，并可打开单栋楼的页面，与前一天对比。已有的演示在下次用新版模拟器启动时会自动获得该看板，无需重新创建。
- **校园演示采用新的校园图。** `campuspulse` 能源看板以俯视图显示校园，标出每栋楼的名称，并在屋顶旁显示其状态。图书馆的告警现在名为“Extra demand above agreed limit”，因为它显示的值是超出限值的部分。已有的演示会在下次用新版模拟器启动时更新。
- **校园演示新增大屏。** “Night desk”会自动轮播 `campuspulse` 校园画面，从校园图到泳池和图书馆，并在触发告警时切换到相应楼宇。已有的演示在下次用新版模拟器启动时会自动获得它。
- **存储已满且磁盘较慢时，边缘代理也能启动。** 以前，打开已存储的事件超过 15 秒时代理会放弃，然后不断重新开始。现在最多等待 10 分钟，并在日志中说明仍在打开。
- **执行中的意图会按指南所述停止（预览，默认关闭）。** 平台现在每分钟都会重新询问：启动意图的人员是否仍拥有启动所需的全部三项权限，以及意图的所有者是否仍符合条件。任何一方不再符合，意图就会停止。如果没有得到答复，则不会续期批准。当设备组超过已批准的上限时，意图也会停止；其批量变更之间的间隔绝不会短于已批准规格中的 `reconcile.minIntervalSeconds`。已停止的意图需要重新审核。参见[执行限制](../guides/intents.md#acting-intents-limits)。

## 较早版本 {#older-releases}

新增次版本发布线时，最早一条完整记录的发布线会以简短条目移到此处。在网站仍发布该版本期间，每个条目链接到该版本文档中的完整说明（保持其发布时的内容）；网站保留最近的四个版本，指向更早版本的链接会改为打开本页中该版本的条目。每个条目还链接到其 GitHub 发布页面。所有版本都列在 [GitHub Releases](https://github.com/devicechain-io/devicechain/releases) 上。

### v2.0.0 — 批量变更支持固件、更安全的硬件更换与可分享的仪表板 {#v200-upgrade}

<ReleaseNoteAnchor id="v200-before-upgrade" /><ReleaseNoteAnchor id="v200-whats-new" />

完整说明：[v2.0 文档](/2.0/deployment/releases-and-upgrades#v200-upgrade)。GitHub 发布：[v2.0.0](https://github.com/devicechain-io/devicechain/releases/tag/v2.0.0)。

### v1.18.0 — 通往 v2.0 的过渡版本、控制台中的批量变更与更丰富的仪表板 {#v1180-upgrade}

<ReleaseNoteAnchor id="v1180-before-upgrade" /><ReleaseNoteAnchor id="v1180-whats-new" />

完整说明：[v1.18 文档](/1.18/deployment/releases-and-upgrades#v1180-upgrade)。GitHub 发布：[v1.18.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.18.0)。

### v1.17.0 — 批量变更可启用设备并编辑组成员关系 {#v1170-upgrade}

<ReleaseNoteAnchor id="v1170-before-upgrade" /><ReleaseNoteAnchor id="v1170-whats-new" />

完整说明：[v1.17 文档](/1.17/deployment/releases-and-upgrades#v1170-upgrade)。GitHub 发布：[v1.17.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.17.0)。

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
