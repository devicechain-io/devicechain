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

- **[v1.17](#v1170-upgrade)**: [v1.17.0](#v1170-upgrade)
- **[v1.16](#v1160-upgrade)**: [v1.16.0](#v1160-upgrade)
- **[v1.15](#v1150-upgrade)**: [v1.15.0](#v1150-upgrade)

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

运行 `helm upgrade` 前，请检查滚动更新所需的 PostgreSQL 连接预算。从 v1.16 开始，
每个 AI 推理或出站连接器 Pod 都需要为每个 PostgreSQL 分片组的用量回执额外计入一个连接。
将这些连接加到所有可能同时运行的 Pod 的业务连接池容量中，包括滚动更新期间并行运行的新旧 Pod。
开始升级前，请确认登录角色的连接上限和服务器的 `max_connections` 都能容纳这一峰值。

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

:::caution 仅用 chart 安装的实例还需注意两点
- **使用 `instance.existingSecret` 时，请自行创建所需的 `instance.configMountSecret` 副本。** chart 不会代为准备它，而 `dcctl upgrade` 也不适用于仅用 chart 安装的实例。除非你已创建名为 `dci-<instance.id>-config-mount-` 加 16 位小写十六进制字符的带版本副本，否则请将该值留空。
- **升级前，请从 `extraEnv` 中移除 `DC_POD_UID` 以及 event-management 的 `DC_REPLAY_WRITER_ROLLOUT`。** chart 会自行设置这两个变量；若发布配置设置了其中任何一个，渲染将失败并指出该条目。
:::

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

在已有集群上，`dcctl install` 和常规（非试运行）的 `dcctl upgrade` 会检查实时的 Instance CRD 以及安装者的权限。在 install 把现有 CRD 的存储版本从 `v1beta1` 切换到 `v1` 之前，它要求提供针对该 CRD 的 UID、经过验证的控制平面快照回执。如果规划之后声明中的镜像仓库、镜像版本、配置档或额外功能区发生变化，请检查这一变更，并基于当前声明重新运行升级。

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

### v1.16.0 — Instance 存储在受保护的滚动升级下切换到 v1 {#v1160-upgrade}

#### 升级到 v1.16.0 前 {#v1160-before-upgrade}

- **重新获取集群锁之前，请先停止旧版 `dcctl` 进程。** 旧进程恢复后仍可能继续删除功能区的数据库登录角色、替换新持锁者创建的凭据或覆盖告警路由。新版命令行工具在每次执行这些写入操作前都会检查集群锁，仅在功能区凭据不存在时才创建凭据，并拒绝与其他写入冲突的 Alertmanager Secret 或 Instance 路由注解更新。已发出的请求仍可能完成。
- 如果已部署支持 `facets.set` 的预发布构建，请先升级 `dcctl` 并完成 device-management 滚动升级，再规划或创建新的批量分面变更。较早版本的服务可能会舍入 LONG 输入，较早版本的客户端可能会在发送前去掉分面键的首尾空白。升级后可以使用原始令牌重试已有的创建请求。
- **Helm 写入进程清点。** `claimReadinessCensus.enabled` 默认为 `false`。启用后，Helm 会为 user-management 创建专用 ServiceAccount `dc-<instance.id>-claim-readiness`，并授予它列出实例命名空间中 Pod 的权限。如果 chart 还会创建共享 ServiceAccount，请为 `serviceAccount.name` 选择不同的名称。启用清点前，请从 `functionalAreas.user-management.extraEnv` 中删除 `DC_CLAIM_READINESS_CONFIG_SECRET` 条目（如果存在）。Helm 会将该变量设为实例配置 Secret 的名称，并拒绝覆盖该值。
- **`dcctl upgrade` 现在会在写入任何内容之前获取集群锁，`dcctl install` 和 `dcctl upgrade` 在失去该锁后会停止。** 升级在无法获取集群锁时会拒绝开始，并说明尚未做任何更改。如果另一个 `dcctl` 进程仍在运行，请先停止它：运行中的进程会持续续期，无法被接管。如果某次运行被中止并遗留了锁，请运行 `dcctl instances reclaim`：它会先要求您重新输入持有者名称，再等待一个租约时长以确认持有者已不再续期，然后获取该锁并立即释放。之后请重新运行被中断的命令。两个命令都会在每批集群写入之前再次确认仍持有该锁，因此被其他操作员接管的运行会在下一次写入前停止。已在进行中的写入不会被取消。试运行不会获取该锁。

- **`dcctl upgrade` 会重新检查安装记录并记录升级结果。** 获取集群锁后，命令会重新读取安装记录。如果自制定升级计划以来记录发生了变化，命令就会停止。请重试升级，以便根据新的记录制定计划。如果 Instance 已标记为 `Upgrading` 后升级失败，`dcctl` 会在仍持有锁时尝试记录 `Failed`。如果在记录最终结果前失去了锁，即使滚动部署已经成功，`dcctl upgrade` 也会以非零状态码退出。
- **当 `instance.configMountSecret` 指向不存在的 Secret 时，`helm upgrade` 会拒绝。** 当 chart 能从集群读取实例配置 Secret，但 `instance.configMountSecret` 指向的副本不存在时，升级现在会停止并给出指明该副本的消息，而不再部署等待一个并不存在的 Secret 的 Pod。离线渲染（`helm template`）不受影响。升级前，请从 `instance.existingSecret` 指定的 Secret 创建该副本，或删除该值。运行时配置的根密钥检查现在也能识别经 Unicode 大小写折叠后相匹配的键名。
- **`instance.configMountSecret` 副本的检查与实例配置 Secret 相同。** 当 `instance.configMountSecret` 指向实例配置 Secret 的副本时，`helm upgrade` 现在会拒绝该副本，除非其 `instance-runtime` 条目不包含根密钥，且其 `instance` 条目包含已部署的根密钥。规范 Secret 本来就要接受这两项检查。升级前，请确认该副本与 `instance.existingSecret` 指定的 Secret 含有相同的两个条目。
- **多平台发行镜像。** 对于使用格式版本 2 清单的发行版，`dcctl` 使用多平台索引摘要固定已发布的镜像。v1.18 桥接检查要求固定这些索引摘要，并接受运行时报告的索引摘要或与节点平台对应的子清单摘要。不带参数的升级会保留实例所声明版本的固定摘要，即使由更新的 `dcctl` 执行也是如此，因此在共享的 Operator 已升级后，仍可在实例的固定版本上修复该实例。在以下情况下，升级将停止，而不会用标签替换固定的摘要：实例的 Helm 发布固定的是另一个版本的镜像（例如未完成的升级，包括留下失败 Helm 修订版本的升级），或者消息代理已固定而实例的 Helm 发布缺失，或者消息代理仍在运行另一个版本的摘要（在使用 `--skip-infrastructure` 升级之后）。要保留声明的版本，请使用该版本的 `dcctl`。要升级，请使用目标版本的 `dcctl`，并用 `--version` 指定该版本；`--version` 必须与运行它的 `dcctl` 一致。
- **`dcctl destroy` 现在必须先取得集群锁。** 如果无法访问集群或其他操作持有锁，删除操作就会停止。请恢复集群访问或等待其他操作完成，然后重新运行 `dcctl destroy`。回收遗留的锁之前，请先停止所有仍可能写入集群的旧版 `dcctl` 进程。
- **Operator 使用 v1 版 Instance API。** 对于由 `dcctl` 管理的升级，请在升级实例前运行本版本的 `dcctl install`。Operator 现在通过 `core.devicechain.io/v1` 监视 Instance 并写入其状态。两个 API 版本均继续提供服务；同一次 `dcctl install` 会将 Instance 的新写入切换到 `v1` 存储。
- **升级期间并发修改 Instance。** 发生冲突时，`dcctl upgrade` 会重新读取 Instance 声明后重试写入，并保留与本次升级无关的编辑。如果冲突持续，Instance 被删除或替换，或者其镜像来源、配置档或额外区域发生变化，该命令会停止。请重新运行升级，以便从重新读取声明开始。
- **`dcctl install` 会将 Instance 的新写入切换到 `v1` 存储。** Instance CRD 仍以完全相同的模式同时提供 `v1` 和 `v1beta1`，因此在滚动升级重叠期间，上一版本的 Operator 和执行器可以继续通过 `v1beta1` 工作。现有 Instance 不会被改写：每个 Instance 会在下一次写入时以 `v1` 存储；在已升级的集群上，Kubernetes 会在 CRD 的 `status.storedVersions` 中保留 `v1beta1`。
- **在现有集群上运行的 `dcctl install` 以及 `dcctl upgrade` 会在获取集群锁之后、应用发行版之前，检查当前的 Instance CRD。** 当 CRD 缺失、尚未就绪、正在删除、未使用 `None` 转换，或者提供的版本不恰好是 `v1` 和 `v1beta1`；当存储版本不恰好为一个；或者 `status.storedVersions` 与该存储版本不符（`v1beta1` 存储时为 `v1beta1`，可附带 `v1`；`v1` 存储时为 `v1`，可附带 `v1beta1`）时，它们会拒绝执行，并在消息中给出修复方法。这两个命令都不会要求存储改写所需的权限：它们都不写入 CRD 的状态，升级不写入存储检查点，安装唯一写入的是一条记录，说明它在新集群上创建的 CRD 从一开始就以 `v1` 存储。如果安装在准备期间所检查的 Instance CRD 被删除或替换，安装也会在应用任何内容之前拒绝执行。试运行的升级会在不获取集群锁的情况下检查 CRD，启用或停用区域的升级不会检查 CRD；没有已完成安装记录的安装允许 CRD 缺失。
- **运行 `dcctl install` 之前，请记录已验证的控制平面快照。** 如果 `dcctl install` 发现现有 Instance CRD 仍使用 `v1beta1` 存储，则在存在已验证的快照凭据之前，它会拒绝将存储切换到 `v1`。全新安装、试运行，以及在已存储 `v1` 的 CRD 上重新安装都不需要该凭据。请让快照负责人确认可以从集群外保存的快照恢复集群的控制平面，然后在 Operator 命名空间（通常为 `dc-k8s-system`）中创建 ConfigMap `dc-instance-storage-snapshot`：将 `snapshotRef` 设为恢复制品的标识符，将 `restoreVerified` 设为字符串 `true`，并将 `crdUID` 设为 `kubectl get crd instances.core.devicechain.io -o jsonpath='{.metadata.uid}'` 的输出。
- **即使 MQTT 5 预览处于关闭状态，`dcctl upgrade` 也会检查预览状态。** 在应用变更之前，它会检查预览登录凭据的 Secret、代理配置和 Helm 发布历史。如果 Helm 和代理都没有显示预览曾激活，它还会检查 Job、Deployment 和 Pod。如果必需的读取失败，升级会停止，并给出以 "Nothing has been changed" 结尾的消息。请恢复访问权限或修复提示中指明的对象，然后重试。
- **单点登录账户关联。** 如果你仍持有在 v1.15 之前生成的账户关联链接，请在将用于完成关联的浏览器中重新发起关联。在 v1.15 中发起的关联，可在 v1.16 滚动升级期间于同一浏览器中完成，有效期仍为十分钟。
- **单点登录代码兑换。** 登录代码如果只包含账户关联和会话纪元两项绑定中的一项，就会被拒绝。签发令牌前，user-management 会检查当前身份状态及其系统角色。已撤销的系统角色不会出现在新令牌中。如果该身份当前拥有系统角色，就无法通过租户的单点登录连接兑换代码。
- **并发编辑 Instance 资源可能需要重新制定升级计划。** 如果 `dcctl upgrade`、`dcctl enable-area` 或 `dcctl disable-area` 正在准备更新，而声明中的镜像仓库、标签、配置档或额外功能区域发生变化，命令会在应用计划前停止。请核对并发修改，然后重新运行命令，以检查并应用更新后的声明。
- **`dcctl upgrade` 会在做出任何更改之前拒绝处于挂起状态的 Helm 发布。** 如果之前的某次运行在 Helm 应用实例发布期间中止（`pending-upgrade`、`pending-install` 或 `pending-rollback`），升级现在会在开始时拒绝执行。此前，Helm 只会在提交发布时拒绝，而那时升级已经改写了凭据和基础设施。拒绝信息建议使用 `helm rollback`，但这只在部分情况下正确。请先确认没有其他 `dcctl` 运行正在应用该发布，再查看 `helm history <release> -n <namespace>`。如果其中有与实例声明相同 DeviceChain 版本的较早修订，请用 `helm rollback <release> <revision> -n <namespace>` 回滚到该修订，然后重新运行升级。切勿回滚到较早 DeviceChain 版本的修订：不支持降级。如果没有这样的修订，例如处于修订 1 的 `pending-install`，请不要回滚，而是按照[灾难恢复](./disaster-recovery.md)处理。**从 v1.17 起，此建议由新的做法取代：**无论哪个版本都不要回滚，请按[升级到 v1.17.0 前](#v1170-before-upgrade)中的说明向前恢复。
- **并发修改升级设置后需要重新制定计划。** 如果值覆盖、分片组、开发出站许可、前端选项或信封记录在计划制定后发生变化，`dcctl upgrade` 会在应用计划前停止，并提示你重新运行命令。
- **升级期间会在更多环节检查集群锁。** 在提交 Helm 发布之前、每次重试声明注解写入之前，以及获取数据库准入锁之后，都会检查集群锁。
- **`dcctl instances reclaim` 只从你确认的持有者手中接管锁。** 如果在你输入持有者之后锁已转到其他持有者手中，回收会拒绝执行并提示你重新运行。如果回收的锁随后无法释放，该命令现在会报告错误，而不是显示锁已释放。
- **用量回执的 PostgreSQL 连接。** 对于 AI 推理和出站连接器，`dcctl` 现在会为每个 Pod 的用量回执额外计入一个 PostgreSQL 连接，包括滚动更新期间临时增加的 Pod。每个 Pod 会按需为其写入回执的每个 PostgreSQL 分片组各打开一个回执连接，并使用该分片组的数据库登录角色，因此分片部署需要为每个分片组各预留一个连接。如果托管升级预检报告容量不足，请先在同一集群上通过 `dcctl install <provider> --max-connections <count>` 提高集群的连接预算，再重试升级。如果实例仅用 chart 安装，请在运行 `helm upgrade` 前检查数据库登录角色的连接上限和服务器的 `max_connections` 是否都有足够余量。有关应计入的连接，请参阅[升级仅用 chart 安装的实例](#chart-only-upgrade)。
- **设备状态和通知策略的滚动升级。** 请按常规滚动升级流程从 v1.15 原地升级。迁移会安装双向同步机制，并将已有的设备不活动告警时间戳和通知策略的设备类型令牌复制到替代列。设备状态回填按 v1.15 写入方的顺序加锁，遇到锁冲突时最多执行 12 轮，每轮间隔五秒。如果争用持续，请等正在进行的写入完成后重试升级。设备状态迁移还会为触发器添加判断条件，在更新未改变两个时间戳中的任何一个时跳过同步。滚动升级期间，两个版本都能看到已提交的写入和清空操作。已弃用的 `DeviceState.inactivityAlarmTime` 和 `NotificationPolicy.deviceTypeToken` 字段以及策略搜索过滤条件 `deviceTypeToken` 均保持原有行为。策略架构现在说明了该字段可能返回的已存储值。`DeviceState.inactivityTimeout` 仍返回 600 秒。请保留旧列和同步触发器。
- **滚动升级期间读取设备群操作。** 设备管理迁移会添加用于设备群快照规划的可空列。数据库连接首次复用迁移前准备好的设备群操作读取语句时，v1.15 的设备管理 Pod 可能返回 `cached plan must not change result type`。请重试读取，或将请求发给已升级的副本。同一迁移随后会添加设备群计数器、一个索引并回填数据。这些步骤运行期间，设备群读取可以继续，但批量操作的写入需要等待；因此在繁忙的安装中，请将升级安排在批量操作较少的时段。
- **为现有安装将来升级到 v2.0 做准备。** 在集群上运行 v2.0 的 `dcctl install` 之前，请完成每个 v1.x Instance 的获准 v1.18 滚动部署。首次运行 `dcctl upgrade` 升级到 v2.0 时，会检查目标 Instance 是否已完成获准的 v1.18 滚动部署，包括检查仍在终止的 Pod。两个命令都要求 Instance CRD 使用 `v1` 存储并报告 `status.storedVersions: [v1]`，且具有已完成的改写记录，或证明 CRD 创建时即使用 `v1` 存储的有效记录。如果集群曾使用 `v1beta1` 存储，请在升级前运行 `dcctl instances rewrite-storage --kube-context <context>`。试运行也会执行这些检查，实际运行时会在持有集群锁后再次检查。`--allow-skipped-minor` 无法跳过这些检查。重试升级时，如果进入 v2 的记录与本次升级匹配，命令会重新验证存储证据，并接受运行获准 v1.18 镜像或目标镜像的 Pod。
- **出站连接器。** 请等所有出站连接器 Pod 升级完成后再更改目标地址。旧版 Pod 仍可能将凭据发送到错误的目标。升级后，请及时发布目标变更。如果草稿和已发布版本的凭据接收方不同，系统会重试投递，消息最终可能进入死信队列。升级期间仍在运行的旧版 Pod 可能留下与目标地址不匹配的凭据。如果在升级过程中编辑过某个连接器，请在升级完成后重新保存该连接器。
- **升级期间可能会收到暂缓发送的通知。** 如果将 `escalationSweepSeconds` 设为负数，升级后的 Pod 会每分钟检查一次因静默时段或抑制窗口而暂缓发送的通知，以及待发送的告警解除通知。升级前已排队且仍符合发送条件的通知可能会在升级期间发出。定时升级告警的功能仍处于关闭状态。
- **请复查升级推出期间进行的成员资格编辑。** 在新旧 user-management Pod 同时运行期间，运维人员与租户管理员对同一成员资格的编辑在两个方向上都不会相互串行：
  - 运维人员在旧 Pod 上收窄某成员的范围，同时租户管理员在已升级的 Pod 上再次保存该成员此前较宽的范围，较宽的范围可能被保留下来。
  - 运维人员在已升级的 Pod 上编辑或移除某成员资格，同时租户管理员在旧 Pod 上修改该成员资格，运维人员的编辑可能依据管理员修改之前的成员资格进行判断。

  所有 Pod 都运行新版本后，这两类编辑都会串行执行，运维人员的编辑也会依据其实际修改的成员资格进行判断。如果您在升级推出期间更改过成员的范围或角色，请在升级完成后确认。
- **从 v1.15 升级期间的租户清除。** 在实例从 v1.15 升级到 v1.16 的过程中运行的租户清除，可能会因数据库死锁错误而失败一次。清除要么全部完成，要么不做任何更改，并且清除协调器会自动重试，因此无需任何操作。如需完全避免该错误，请等滚动升级完成后再启动租户清除。
- **所有 event-management Pod 升级后，跨租户事件信封的报告将不再包含其内容。** 租户与其主题不符的事件信封会被拒绝存储，并在主题所属租户的失败事件列表中报告。已升级的 Pod 现在报告此类拒绝时不附带负载，错误信息也不会提及任何租户。仍运行上一版本的 Pod 在推出完成前仍会在报告中保留信封内容。此类信封本不应出现。如果日志显示升级期间有信封因租户不符而被拒绝，请检查该租户在推出期间的失败事件。

#### v1.16.0 新增内容 {#v1160-whats-new}

- **智能体提案。** 现在，`agentProposals` 每次查询都从同一快照读取总数和当前页的数据，即使查询期间有新提案提交，两者也能保持一致。滚动升级期间，旧版 Pod 返回的页面数据仍可能与总数不一致。
- **批量分面变更会在创建操作之前拒绝无效输入。** 分面键的首尾不得包含空白字符，较大的 LONG 值应直接写成有符号 64 位整数。包含实际 NUL 字符的键或值会被拒绝。分面变更不计入证据未结行数限制，因为服务器在写入每一行时即完成结算。如果目标设备的活动配置使用该分面，系统还会检查变更后配置的类型兼容性和大小，包括 JSON 数字是否在双精度有限范围内。仅作为属性使用的 JSON 分面会保留原始文本。在滚动升级期间，`dcctl bulk-change status` 会在计数可用时显示服务器已应用的数量，并在查看分面证据计数需要已升级端点时给出提示。
- **批量变更可以设置设备分面。** 使用 `facets.set` 为明确指定的设备列表设置一个已声明的共享分面。现有值相同时会跳过。服务器提交写入后会立即记录 `SERVER_APPLIED`。此批量变更要求强制执行写入协议，并确认孤立记录数为零。在滚动升级期间，请通过已升级的端点查看分面变更的进度。
- **批量变更就绪状态。** `bulkChangeReadiness` 报告响应服务的驱动协议，以及各已知类型是否可用于显式设备列表。可执行的类型为 `config.set` 和 `facets.set`。
- **快照批量变更能力发现。** `bulkChangeSnapshotCapabilities` 报告响应服务的快照规划协议、支持的类型及有效限制。启动快照批量变更仍不可用。
- **移除密码现在要求有可用的单点登录连接。** 如果身份唯一符合条件的单点登录连接已禁用或没有获批的发现文档，更新后的 Pod 会拒绝 `clearPassword`。滚动升级期间，如果该连接已启用但未获批准，旧版 Pod 仍可能移除密码，导致该身份无法登录。请在升级期间移除密码前，确认关联的连接可以发起登录。
- **组合变更缩小成员访问范围时遵循与单独变更范围相同的规则。** 如果角色集合不变，`setMemberAccess` 可以按照与 `setMemberScope` 相同的规则保持或缩小成员的访问范围。更改角色集合仍需要分配所请求角色的权限。在保留委托告警确认权限的情况下扩大访问范围，仍然需要 `alarm:write` 和 `role:write`。
- **第二因素重新验证的指标。** 如果登录会话在检查代码之前就已结束，导致重新验证中止，这次检查现在计入 `credential_checks_total`，结果为 `error`。以前计为 `success`。
- 当其他操作员接管集群锁时，dcctl 现在会停止更多写入操作，包括 `dcctl destroy` 中的数据库删除、发布栅栏的数据库设置，以及在共享数据库上等待其他实例准入的引导过程。升级失败后在写入最终状态时若锁被接管，现在会与发布错误一并报告。在读取实例与记录结果之间，如果操作员进行了例行状态更新，成功的升级不会再停留在“升级中”状态：结果会重新读取并记录。当凭据 Secret 因已发生变化而无法删除时，警告现在只给出需要重新运行的 dcctl 命令，不再建议按名称删除。
- **更安全的集群锁接管。** `dcctl install` 和 `dcctl upgrade` 会在重试数据库设置时以及每次发布告警路由前重新确认集群锁。清理操作会核对待删除对象的身份和版本，升级收尾也会保留并发销毁的状态。清理已保存的计划失败时会发出警告，同时保留升级结果。
- **命令下发回执。** 审计记录写入遇到租户的日志容量锁时，命令交付服务会重试。每个重试组都有自己的期限，即使命令下发流量持续不断，到期的重试也会得到执行。每个进程最多保留 64 个待重试组。超出上限的审计记录不再重试，并逐条计入 `queue_full`；命令本身不受影响。
- **控制日志容量。** 只有新增的日志行才会占用额外容量。回执键重复的行不会额外占用容量。容量锁的重试期限结束后，日志可能在短暂的宽限期内再尝试写入一次。
- **设备退出客户或群组后的事件访问。** 新事件在实时订阅和历史查询中的可见性取决于当前的客户分配和访问群组成员关系。旧版本的设备管理 Pod 全部停止后，移除分配或成员关系会从变更后解析的首个事件起生效。变更提交时正在解析、且设备查询发生在变更之前的事件，仍可能带有变更前的访问权限。现有的设备查询会校验缓存中的访问数据，缓存有效时无需额外查询数据库。已记录的事件保留原有的访问权限。
- **`dcctl` 帮助。** `dcctl --help` 现在说明脚本应如何匹配 HTTP 状态码或 GraphQL 错误代码。升级帮助说明仅用 chart 安装时的升级方法，以及 MQTT 5 预览的升级预检。用量导出帮助说明租户清除期间拒绝导出的原因。
- 设备管理现已接入用户管理服务对委托确认告警的权限核验。每个提案都使用提议者本人的登录会话进行核验；只要用户管理服务未确认其当前权限，提案即被拒绝。用户管理服务还新增了预览查询 `delegatedAlarmAckProposalAuthority` 和 `delegatedAlarmAckReviewAuthority`：前者检查提议者对某个客户的当前成员资格，后者检查审核者本人的登录会话、当前第二因素以及双方的当前成员资格。这仅是基础工作：目前尚无已发布的 API 可提交此类提案，且用户管理服务默认关闭此核验。将来可以提交提案时，提案只会记录回执，不会更改任何告警。
- **批准执行器版本时的提示更加精确。** 当 Kubernetes 返回 BadRequest 且诊断信息包含 `unknown field "spec.approvedReleases"` 时，`dcctl` 会建议运行本版本的 `dcctl install`。
- **执行器根据 Kubernetes API 中的最新数据作出决定。** 如果操作需要查看目标 `Instance`，执行器会直接从 API 服务器读取它。记录决定前，执行器还会直接查询 `InstanceOperation`。如果从 API 读取的操作已有最终结果，执行器会保留已记录的状态，也不会在 `dc_executor_decisions_total` 中重复计数。
- **FleetManager（预览）：Operator 中可选启用的观察器。** Operator 二进制新增 `--fleet-manager` 模式，以及 `core.devicechain.io/v1alpha1` 中集群范围的 `FleetManager` 类型。在此模式下，Operator 仅监视 `FleetManager` 资源并记录观察到的每个资源，不执行任何操作。该模式不能与 `--executor` 同时使用。默认的 Operator 清单既不安装该 CRD，也不启用该模式，因此除非您自行部署，否则您安装或升级的实例不受影响。
- **发布构建工具链。** 本版本使用 Go 1.27.5 和 `golang.org/x/net` v0.64.0 构建。
- **MFA 变更与接受邀请。** 在开始注册 MFA、更换恢复代码或停用 MFA 之前，user-management 会重新检查身份状态。如果身份已不存在、已停用，或会话纪元已变化，就会拒绝变更。接受邀请或由运维人员授予系统角色、添加租户成员时，系统现在会在同一把锁的保护下检查当前身份状态，再写入变更。如果并发的邀请接受操作先设置了账户密码，运维人员授予系统角色或添加成员的操作就会被拒绝。更多并发请求现在也能正确处理：移除密码和解除单点登录连接的关联会依次检查，因此不会同时成功而使账户无法登录；移除成员与该成员接受邀请不再冲突；两个租户同时邀请对方的成员时都能成功；接受邀请也不会再覆盖另一请求刚刚设置的密码。
- **`dcctl install` 只按检查时的状态写入 Instance CRD。** 现在，只有当 Instance CRD 的 UID 和 `resourceVersion` 均与存储复查时一致时，Operator 应用才会写入它。如果检查时没有 CRD，应用只会创建一个。如果 CRD 在检查后被替换或编辑，或者在此期间有人创建了 CRD，安装会在应用其他任何内容之前停止，并提示你重新运行安装，重新运行时会再次检查 CRD。安装还会在 Operator 应用的每个对象之前确认自己仍持有集群租约，而不只是在开始前确认一次。
- **`dcctl instances rewrite-storage --kube-context <context>` 用于完成 Instance 存储迁移。** 在 `dcctl install` 将 Instance 的新写入切换到 `v1` 之后，该命令会通过 `v1` 端点改写切换前存储的每个 Instance，重新列出全部 Instance 进行核对，然后才从 Instance CRD 的 `status.storedVersions` 中移除 `v1beta1`。它需要与安装时相同的已验证 `dc-instance-storage-snapshot` 凭据，运行期间持有集群锁，并在首次看到 `v1` 存储后等待一分钟再开始改写，为所有 API 服务器采用这一切换留出时间；Kubernetes 不报告每个服务器的存储版本，因此这段等待只是余量，而非证明。如果两次运行之间 CRD 的 generation 发生变化，等待会重新开始。如果改写中断，重新运行即可继续，包括在移除 `v1beta1` 之后中断的情况。由 `dcctl install` 在新集群上创建的 CRD 从一开始就以 `v1` 存储，并会被记录为无需改写。Instance API 的两个版本均继续提供服务。只要 `v1beta1` 仍在 `status.storedVersions` 中，命令就会在执行迁移写入前检查改写所需的权限，包括更新 Instance、访问检查点 ConfigMap 和更新 CRD 状态所需的权限。集群锁页面列出了这些权限。
- **MQTT 5 预览版。** 如果消息代理拒绝订阅会话断开通知或监听器专属的控制主题，监听器将拒绝启动。如果权限在运行期间被拒绝，监听器将关闭现有连接并保持未就绪状态。请恢复这两项权限并重启监听器。预览功能仍默认关闭。
- **user-management 的 `tenantGovernance` 新增 `incarnation` 字段。** 它是租户的创建时间，因此在租户令牌被重新使用时会改变。device-management 读取它，用于标记今后可能提供 QoS 1 上行的 MQTT 5 预览会话。在所有已发布的配置中，QoS 1 仍然关闭。在上一版本的 user-management Pod 仍在运行期间，该字段可能缺失；受影响的设备只能以 QoS 0 连接。只要 user-management 无法给出完整答复，情况都相同：会话以 QoS 0 接入，不带该标记，并照常进行身份验证检查。经 user-management 确认不存在或已删除的租户会被拒绝。
- **MQTT 5 预览进程配置。** `dc-mqtt5-frontend` 监听进程通过 `DC_MQTT5_PREVIEW_GENERATION` 和 `DC_MQTT5_LISTENER_PASSWORD` 配置 QoS 1。event-sources 的消息转交功能读取同一个代次值，以及各自用途的密码 `DC_MQTT5_WORKER_PASSWORD` 和 `DC_MQTT5_HANDOFF_APP_PASSWORD`。只要为某个进程设置了其中任意一项，就必须设置该进程所需的全部变量，且代次值必须是不带前导零的正整数，否则该进程会拒绝启动。将这些变量留空，监听进程就只使用 QoS 0，消息转交功能也会保持关闭。
- **多平台镜像的发布状态。** 当 `dcctl` 将功能区镜像固定到某一索引时，无论容器运行时报告的是该索引的摘要，还是该索引为节点自身操作系统和架构列出的平台清单摘要，Operator 都能识别正在运行的版本。如果摘要无关、属于其他平台的清单，或运行时未报告镜像 ID，升级将保持进行中状态。为读取各节点的平台，Operator 的 ClusterRole 新增对 `nodes` 的 `get` 权限。
- **设备更新。** 所有 update-management Pod 升级完成后，延迟到达的分配请求不再覆盖替换设备的当前更新任务。如果数据库错误中断了金丝雀设备的任务下发，该任务会保持待处理状态，等待重试，后续批次也会暂停推进。
- **更安静的回执失败日志与共享的事件访问缓存重新加载。** 当一批用量回执无法写入时，AI 推理和出站连接器仍会在回执指标中统计每一条未能写入的回执，但每个服务进程最多每分钟记录一次警告，而不是每个失败批次记录一次。另外，设备管理现在会让针对同一键和图版本的并发事件访问缓存重新加载共享一次数据库加载，从而降低重新加载高峰期间的数据库负载。
- **发布镜像索引验证。** `dcctl` 可以读取支持验证的发布清单，无需连接镜像仓库即可校验已发布的镜像索引摘要及其 Linux amd64 和 arm64 条目。已有发布清单仍可读取。
- **失败事件重放验证。** 如果只需要 `instance-runtime` 的工作负载可以通过卷或环境变量读取专用 Secret `dci-<id>-root-key` 中的 `rootKey`，`dcctl replay preflight` 就会报告阻塞项。验证重放清单时，如果已签名的批准声明包含重复的 JSON 键，也会被拒绝。按 Unicode 大小写折叠规则处理后相同的键也视为重复。
- **服务令牌权限上限。** 此上限现在允许 `event-management` 请求 `usage:read`，为将来的用量报告做准备。
- **服务领域令牌指标。** `devicechain_usermanagement_area_mint_requests_total` 现在包含带有 `area="fleet-manager"` 的时间序列。这些序列的初始值为零，在实例部署中保持为零。
- **租户控制声明就绪查询（仅供参考）。** 管理 GraphQL API 上的 `tenantControlAdmissionReadiness`（需要 `tenant:read`）按租户报告会阻止声明生效的阻塞项：旧版写入进程、缺失观测、过期的策略或命令分发证据，以及数据库防护。它是只读的参考信息。其依赖的写入进程清点默认关闭：在 `claimReadinessCensus.enabled: false` 时，user-management 没有列出 Pod 的凭据，因此每个租户都会针对 device-management 和 command-delivery 报告 `WRITER_INVENTORY_UNAVAILABLE` 和 `STORE_EVIDENCE_UNAVAILABLE`，查询无法识别旧版写入进程。在 Helm chart 中设置 `claimReadinessCensus.enabled: true` 后，只有 user-management 获得一个专用 ServiceAccount，可列出实例命名空间中的 Pod。查询使用绑定到租户、功能区和 Pod 的短期凭据探测可访问的写入进程，并为每个功能区最多采用一份经过验证的完整存储证据。无论标签如何，查询也会纳入引用已知共享凭据 Secret 且尚未终止的 Pod，并将无法验证的写入进程报告为阻塞项。在 v1.16 中没有任何租户会显示为就绪，因为声明生效需要本版本未包含的账本支持。请不要等待阻塞项消失。整个 v1.16 期间，控制声明继续以 SHADOW 模式运行，即使某项控制保留原本会拒绝命令或共享属性写入。
- **更安全地重试 `dcctl upgrade`。** 只有所有代理报告的证书到期时间都与 Secret 中的证书一致时，升级才会发布该到期时间。如果上次运行跳过了重启，代理仍在提供旧证书，请重启代理的 StatefulSet，然后重试升级。Helm 发布失败后，`dcctl` 会在为恢复而重启每个服务 Deployment 前确认自己仍持有集群租约。
- **用量回执指标。** 部署后，AI 推理和出站连接器会在后台尽力记录用量回执。每项服务都会按原因统计未能写入的回执。回执写入有时间预算，由各租户共享。在租户擦除完成前进入队列的回执不会写入，并计入 `tenant_purged`。`dcctl usage export` 仍报告事件用量。
- **用量回执队列容量。** 推理和出站连接器 Pod 将每个租户可占用的待处理回执队列限制为一半，并将最后 256 个位置留给没有待处理回执的租户，以便在写入积压时为其他租户留出空间。升级后的 Pod 通过新的 `ai_inference_usage_receipts_lost_by_tenant_total` 和 `connector_usage_receipts_lost_by_tenant_total` 计数器，按 `tenant` 和 `reason` 统计未能写入的回执。最先出现此类回执的 256 个租户各有自己的 `tenant` 标签，之后的租户共用 `tenant="__overflow__"`。原有的按原因计数器继续报告所有租户的合计值。
- **复用仪表板令牌。** 删除仪表板并复用其令牌后，尚未完成的查看请求不会再显示新仪表板的历史版本，尚未完成的删除操作也不会删除新仪表板。如果发布操作已锁定仪表板，删除操作会等待发布完成。滚动升级期间，这些保护措施适用于由新版 Pod 处理的读取和删除请求。
- **事件处理。** 租户清除期间被拦截的迟到规则发布消息不会再重新启用检测。如果修复时已保存规则，但无法重新加载当前生效的配置文件版本，系统会在下次对账时重试安装规则，无需重启服务。
- **自动化配置计数。** 当某个非活跃租户有大量待处理的请求，或系统无法读取已发布的意图时，其他租户的配置计数仍会继续刷新。
- **AI 提供商。** 如果因并发编辑或数据库写入错误而无法更改目标地址，提供商会保留原有的 API 密钥。推理服务现在使用同一个数据库快照检查模型分配和访问授权。
- **确认之后实例若有变化，`dcctl destroy` 会停止。** destroy 在取得集群锁之前请求确认。如果在此期间另一位运维人员销毁或重建了该实例，destroy 现在会在删除任何内容之前停止，并提示你重新运行。因其他操作持有锁而停止的 destroy 不再留下本地标记，此前该标记会导致 `dcctl bootstrap` 和 `dcctl upgrade` 拒绝该实例。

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

## 较早版本 {#older-releases}

新增次版本发布线时，最早一条完整记录的发布线会以简短条目移到此处。在网站仍发布该版本期间，每个条目链接到该版本文档中的完整说明（保持其发布时的内容）；网站保留最近的四个版本，指向更早版本的链接会改为打开本页中该版本的条目。每个条目还链接到其 GitHub 发布页面。所有版本都列在 [GitHub Releases](https://github.com/devicechain-io/devicechain/releases) 上。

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
