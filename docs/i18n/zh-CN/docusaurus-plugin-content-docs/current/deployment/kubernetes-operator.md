---
sidebar_position: 3
title: 部署与 Operator
---

# 部署与 Operator {#deployment--operator}

DeviceChain 分两层部署，每层都由一个 `dcctl` 命令就位：

- **`dcctl install`** 准备**集群**。它安装所有实例共享的前提组件，以及 Kubernetes **Operator**（基于 controller-runtime 构建）和资源定义。它不处理任何特定实例。
- **`dcctl bootstrap`** 创建**实例**。它写入集群范围的 **`Instance`** 资源，声明即将构建的内容，再由 **Helm Chart** 渲染该实例的工作负载。

Operator 监视 `Instance` 资源。租户不在其职责内：租户是控制平面数据库记录（参见[自定义资源](#custom-resources)）。

:::note 状态
已可用：Helm Chart 渲染各服务工作负载和配置，`dcctl bootstrap` 与 `dcctl upgrade` 驱动实例生命周期。Operator 观察 `Instance` 资源，并把它观察到的实例工作负载情况写入该资源的[状态](#instance-status)。它的另一项工作针对使用 [`--backup-snapshot-class`](./bootstrap.md#snapshot-base-backups) 安装的集群：每十分钟删除已超出恢复窗口的数据库卷快照基础备份，CloudNativePG 不会执行这项清理。按环境划分的 Kustomize 覆盖层已规划，但尚未开始。
:::

`kubectl get dci` 无需读取工作负载即可回答“是否在运行、版本是什么”：

```text
NAME   PROVIDER   CLUSTER           PROFILE   REQUESTED   OPERATION   READY   RUNNING   AGE
prod   local      kind-devicechain  default   v1.0.3      Ready       True    v1.0.3    12d
```

## 使用 dcctl 安装 {#deploying-with-helm}

按照[安装指南](./bootstrap.md)准备集群并创建实例。[终端安装器](./install-terminal-ui.md)会引导你运行相同的命令。

```bash
dcctl install local --compact
dcctl bootstrap local devicechain --host localhost --no-tls
```

`deploy/helm/devicechain` 中的 Chart 渲染：

- 每个已启用功能域对应一个 Deployment 和 Service；
- 各服务配置 ConfigMap；
- 实例配置 Secret。它携带持久化凭据，因此使用 Secret，而不是 ConfigMap。

每个 Pod 都暴露 `/healthz`（存活检查）和 `/readyz`（就绪检查），因此未就绪的服务不会参与流量分配。

可以通过具名配置档或显式服务集合选择运行哪些服务：

| 配置档 | 功能域 |
|---|---|
| `default` | user-management、device-management、event-sources、event-management、device-state、dashboard-management、command-delivery、notification-management、event-processing、update-management——标准系统，也是未设置配置档时的选择 |
| `full` | 此构建发布的全部功能：`default` 加 `ai-inference`、`outbound-connectors`、`mcp`、`sparkplug-ingest`、`lwm2m-ingest`、`automation`；这些功能不包含在 `default` 中，因为每一项都需要明确作出决定（付费提供商密钥、出站访问接口、面向代理的 API、绑定独立入站端口的 Sparkplug B 或 LwM2M 设备传输、按需启用意图管理） |
| `telemetry` | user-management、device-management、event-sources、event-management、device-state、dashboard-management |
| `ingest-only` | user-management、device-management、event-sources |

### 机密存储根密钥 {#root-key}

每种配置档都需要实例的**机密存储根密钥**。所有配置档都运行的 `user-management` 会用它封装登录令牌签名密钥。存储集成凭据的功能域也用它封装凭据。缺少时，Chart 会使渲染失败，而不是让 `user-management` 陷入崩溃重启循环。

全新安装时，`dcctl bootstrap` 生成根密钥并默认托管（`--no-escrow` 可关闭），`dcctl upgrade` 沿用该密钥。更换密钥会导致无法读取已存储的机密，也无法登录。

chart 将根密钥保存在 `dci-<id>-root-key` 中。只有启用且需要打开机密存储或派生凭据密钥的区域才会挂载该 Secret。
chart 可以根据 `instance.config.infrastructure.secrets.rootKey` 生成该 Secret。使用外部密钥时，
`instance.existingRootKeySecret=dci-<id>-root-key` 指向实例命名空间中设有 `immutable: true` 的 Secret，
其 `rootKey` 条目保存原始的 Base64 编码 32 字节密钥。

Chart 需要连接到集群才能将提供的密钥与已部署的副本进行比较。Argo CD、`helm template | kubectl apply` 和客户端 `--dry-run` 都会跳过这项检查。Chart 和 dcctl 创建的专用 Secret 不可变，因此即使应用的是离线渲染的清单，Kubernetes API 也会拒绝修改其中的密钥。旧版配置存放在另一个 Secret 中，仍可能被修改。请使用 dcctl 或连接到集群的 Helm 从内联密钥切换到外部根密钥 Secret。离线切换可能会删除 v1.11 Pod 重启所需的旧版副本。如果配置仍由 Helm 管理，请保留原来的内联值。

若同时设置了 `instance.existingSecret`，请向 `dci-<id>-config` 添加 `instance-runtime` 条目，在其中存放去掉 `infrastructure.secrets.rootKey` 的实例 JSON，并将 `instance.existingSecretChecksum` 设为该文档的 SHA-256 摘要。在 v1.12 中，请让两个条目都保持最新：使用根密钥的区域会永久挂载 `instance`，删除它会导致这些区域的下一个 Pod 无法启动，而不更新它则会让它们沿用过期的配置。后续版本会说明何时可以移除 `instance`。

由 dcctl 或 Helm 管理 `dci-<id>-config` 时，两项配置会保持同步。若手动编辑共享 Secret，请对两个条目应用相同的配置更改。使用根密钥的区域读取 `instance`，挂载此共享 Secret 的其他区域读取 `instance-runtime`，其中包含省去根密钥的同一份配置。`automation` 等拥有独立精简配置 Secret 的区域需要单独配置。手动编辑不会自动重启 Pod，因此请重启受影响的 Deployment。对于由 `dcctl` 管理的配置，请使用 `dcctl upgrade` 重新生成这两个条目并滚动更新 Pod。

### 已发布版本 {#released-version}

按照[安装指定版本的步骤](./releases-and-upgrades.md#installing-a-specific-version)选择版本。

如需升级，请参阅[滚动升级](./releases-and-upgrades.md#rolling-upgrades)。如果实例最初是直接使用 Helm 安装的，请参阅[升级现有的 Helm 安装](./releases-and-upgrades.md#chart-only-upgrade)。

### 服务选择规则 {#selection-rules}

`user-management` 和 `device-management` 是必需核心。`event-management`、`device-state` 和 `command-delivery` 各自可选。如果选择中遗漏必需核心服务，或遗漏已启用服务的硬依赖，Chart 会**使渲染失败**，因此安装时就能发现无效拓扑，而不是等到 Pod 崩溃重启。应用时根据 Chart 的 `values.schema.json` 验证配置值。

## 集群内执行器（Preview） {#in-cluster-executor}

`dcctl install` 会添加 `ExecutorEnrollment` 和 `InstanceOperation` 两种预览版资源定义。
部署执行器需要显式注册。在[运行器已连接](#executor-runner)期间，执行器接受针对所有者已批准的实例和版本的升级与功能区域更改。
其他有效请求会以 `NotExecutableInThisBuild` 为由被拒绝。
与每次发布一样，旧版 dcctl 会拒绝操作已由 1.9 版 `dcctl install` 更新资源定义的集群。

提供方管理员可以注册一个所有者以及按 SHA-256 摘要固定的镜像。注册要求集群中
**每个** Instance 都有指纹与已部署根密钥匹配的托管文件（`OwnerOffline`）。
默认使用现有的 dcctl 托管目录；`--escrow-dir` 可指定另一个目录，其中仍使用
`<instance>-rootkey.escrow` 文件名。重新运行 `dcctl bootstrap` 会核对托管文件并补写
缺失文件。发现不匹配时，应先调查原因再替换文件。

```bash
dcctl executor enroll --owner platform --image "$EXECUTOR_IMAGE" --kube-context prod
dcctl executor status --kube-context prod
dcctl executor unenroll --kube-context prod
```

将 `EXECUTOR_IMAGE` 设置为完整的 `ref@sha256:<64 位小写十六进制数字>`。注册会安装
`dc-executor-system` 命名空间、ServiceAccount、固定镜像的 Deployment、执行器 RBAC、
未绑定的请求方 ClusterRole 以及 `ExecutorEnrollment/cluster`。
它不会写入 Secret、凭据文件或 kubeconfig。权限预检仅供提前检查，不能保证应用成功；
应用失败时会逐个报告对象结果。注册最多等待五分钟，确认部署完成，且 Ready 状态是针对
当前代数及固定镜像的观察结果。`--dry-run` 执行检查并打印计划，但不应用。
Status 显示声明、能力、条件及非终态 InstanceOperation；集群未注册时也成功退出。

注销会保留实例、操作历史和资源定义。存在未完成操作时，必须先用 `--force` 将其标记为
`Refused/Unenrolled`。这一显式管理员恢复操作是唯一由执行器之外的主体写入操作状态的
情况：在移除执行器前关闭请求，并通过资源版本检查保留并发产生的终态裁决。
注销会等待执行器命名空间消失。

注册会为命名空间添加 `app.kubernetes.io/managed-by: dcctl-executor` 标签。
如果已有的 `dc-executor-system` 命名空间缺少该标签，注册和注销都会在任何更改前拒绝，
即使使用 `--force` 也一样。删除命名空间时会以已观察到的 UID 为前提条件。
如果既无注册资源也无自有命名空间，注销会报告 "not enrolled"，且不作任何更改。
修改已有注册的 `owner` 或 `escrowDelivery` 也会在应用前被拒绝；请先注销，再用新值注册。

### 已批准的版本 {#executor-approved-releases}

除非 Bootstrap 或 Upgrade 请求指明其版本（`spec.release`），且该版本已在注册上获批，
否则执行器会以 `ReleaseNotAllowed` 拒绝该请求。请使用该版本自己的 `dcctl` 批准版本：

```bash
dcctl executor releases allow --kube-context prod
```

正式发布的 `dcctl` 携带其版本的 chart 摘要以及该版本发布的每个镜像的摘要；
`dcctl version` 在 `manifest:` 行显示这份列表的摘要。批准操作把它们记录在
`ExecutorEnrollment/cluster` 的 `spec.approvedReleases` 下。执行器在验证请求时会检查这些批准记录。
开发构建的 `dcctl` 不含发布版本的摘要，因此会拒绝批准版本。
批准不可编辑或删除：以相同摘要再次批准同一版本不会有任何变化，摘要不同则会被拒绝。
如需重新开始，请先注销再重新注册。重新注册会保留已有的批准。

1.15 之前的执行器使用执行器协议 1，该协议没有批准机制。由 1.15 `dcctl` 创建的注册声明协议 2，
因此较旧的执行器镜像会将其报告为 `ProtocolUnsupported`，且不作任何裁决；请注册同一版本的执行器镜像。
注册的协议版本只升不降，且批准要求协议 2：集群会拒绝更低的协议。较早版本的 `dcctl executor enroll`
会在注册处被拒绝，但它可能已经把执行器指向了自己的镜像，该镜像随后会报告 `ProtocolUnsupported`；
请再次运行本版本的 `dcctl executor enroll` 予以恢复。

即使执行器未注册，遇到冲突的 InstanceOperation 时，`bootstrap`、`upgrade`、功能区变更、
`destroy`、`instances release` 和 `instances reclaim` 都会停止。只有协议 1 和 2 的
`Refused`、`Failed` 和 `Succeeded` 才视为终态，且判定上记录的执行器协议也必须是 1 或 2。
`dcctl install` 也不例外：它会替换所有实例共享的前提组件，因此任何实例存在冲突的
InstanceOperation，或任何实例的基础设施状态由目标端托管时，它都会停止。注销前请先停止分发请求。
`dcctl executor unenroll --force` 只能拒绝这两种协议中阶段为空或 `Pending` 的请求。
如果协议更新或目标端托管基础设施状态，请使用对应版本。

如果执行器已永久消失，请按照 `dcctl executor unenroll --help` 的说明操作。先阻止重启，
确认所有工作均已停止并核对状态，再清理孤立操作。请先将操作归档，删除时要求 UID 和
resourceVersion 均与归档一致。仅凭 Lease 过期无法确认工作已停止。

这些命令还会读取 Operator 命名空间（`dc-k8s-system`）中的 `dcctl-infra-custody` ConfigMap。
目前没有任何版本会写入它。其格式为 `version: "1"`，外加每个由目标端托管基础设施状态的实例
一条 `instance.<名称>: target` 条目。该 ConfigMap 不存在时，行为不变。如果其中列出了该实例、
包含本版本无法识别的版本、键或所有者，含有 `binaryData`，或者无法读取，命令就会停止。
请勿手动创建或编辑它。

集群中没有 `InstanceOperation` 定义时，只有在 dcctl 确认该定义不存在后才能通过这些检查，
这需要对 `customresourcedefinitions` 的 `get` 权限。如果定义存在但不提供本 dcctl 的 API 版本，
或者无法读取确认结果，命令就会停止。

### 执行已批准的请求 {#executor-runner}

只有在你允许之后，并且你的运行器处于连接状态时，提供方才能更改你的实例。运行器就是在已管理该实例的机器上
运行的 `dcctl`：它使用该机器上的实例基础设施状态和托管文件，两者都不会离开该机器。

```bash
dcctl executor manage prod --plan "$PLAN" --kube-context prod
dcctl executor run local --kube-context prod
```

- `dcctl executor manage` 允许已注册的提供方按照指定的纳管计划请求更改一个实例，该计划的摘要（`sha256:` 加 64 个字符）由提供方提供，
  此处保存在 `$PLAN` 中。
  `dcctl executor unmanage` 用于撤回。
- `dcctl executor run` 逐个执行已接受的请求，直到你停止它。每个请求都会先预演，并经过与手动输入命令相同的检查。
  运行器只部署其自身 `dcctl` 的版本，因此在升级到新版本之前，请先用新版本运行 `dcctl install`、
  `dcctl executor enroll` 和 `dcctl executor releases allow`。

请求以 `Succeeded` 或 `Failed` 结束，其原因会说明是否更改了任何内容。如果运行器在更改期间停止，下一个运行器会从
实例本身读取更改的结果。如果更改中途被切断，则以 `Interrupted` 结束：请使用 `dcctl instances reclaim`
释放已停止运行的锁，然后重新请求更改。

### Bootstrap 请求 {#executor-bootstrap-requests}

Bootstrap 请求在封闭的 `spec.bootstrap` 块中声明执行时拟安装的内容：一个 `profile`
（`default`、`full`、`telemetry` 或 `ingest-only`）、一个 `size`（`base`、`compact`、`perf-12k`、
`perf-16k` 或 `perf-20k`，即 `dcctl bootstrap --size` 接受的名称），以及可选的 `extraAreas`，
即在该 profile 之外添加的功能区域，最多 32 个且每个只能出现一次。除此之外不能声明任何内容：
没有 Helm 值，也没有实例配置。该块要求执行器协议 2，只属于 Bootstrap，并且与请求的其余部分一样，
创建后不可更改。

执行器在检查版本之后才检查该块：版本缺失或未获批准的 Bootstrap 会先以 `ReleaseNotAllowed` 被拒绝。
随后，对于没有该块，或包含执行器不认识的 profile、size 或区域，或包含目录拒绝的区域组合的 Bootstrap，
执行器会以 `BootstrapInputInvalid` 拒绝。如果根据 profile 和 `extraAreas` 解析出的任一区域在已批准的版本中没有镜像，同样会以 `BootstrapInputInvalid` 拒绝。它会把所接受选项的摘要记录在 `status.inputDigest` 中，
一经写入便不再更改。请求可以在 `spec.bootstrapDigest` 中声明其期望的摘要；当该摘要对应的是其他选项时，
执行器会以 `BootstrapDigestMismatch` 拒绝，此时 `status.inputDigest` 给出执行器针对所提交选项计算出的摘要。`extraAreas` 的顺序不影响摘要。本 Preview 中没有运行器执行 Bootstrap，因此
块被接受的请求仍以 `NotExecutableInThisBuild` 结束。

### 执行器指标 {#executor-metrics}

执行器有三个计数器。`dc-executor-system` 中的部署默认用 `--metrics-bind-address=0` 关闭指标端点。
要采集这些指标，请将该参数改为 `--metrics-bind-address=:8080`，再配置 Prometheus 抓取执行器 Pod。
chart 的 Prometheus 默认不抓取该命名空间。计数器没有 `devicechain_` 前缀，也没有实例或操作标签。

| 指标 | 含义 |
| --- | --- |
| `dc_executor_decisions_total{verdict,reason}` | 统计写入 `InstanceOperation` 的每次判定，包括等待运行器接手时原因是 `Accepted` 的 `Pending` 判定。对于 `Refused` 判定，`reason` 标签指明未通过的检查，包括注册或目标实例检查（`StaleEnrollment`、`InstanceExists`、`InstanceNotFound`、`StaleTarget`）、[版本批准检查](#executor-approved-releases)（`ReleaseNotAllowed`）或 [Bootstrap 参数检查](#executor-bootstrap-requests)（`BootstrapInputInvalid`、`BootstrapDigestMismatch`）。没有已连接的运行器可以执行的请求会以 `NotExecutableInThisBuild` 为由被拒绝。 |
| `dc_executor_operations_skipped_total{reason}` | 执行器跳过的操作数，原因是请求指定了更新的协议（`protocol`）或未知的动作（`action`）。 |
| `dc_executor_status_writes_total{kind,result}` | 写入 `InstanceOperation` 或 `ExecutorEnrollment`（`kind`）状态的尝试，按 `result` 区分：`success`、`conflict`（另一个写入者抢先；执行器立即重试）或 `error`。偶尔的冲突属正常。`error` 速率持续偏高，说明执行器无法写入状态，操作因此一直没有判定；请检查执行器的日志及其 RBAC。 |

## 自定义资源 {#custom-resources}

`dcctl install` 定义四种集群范围的自定义资源：

- **`Instance`**（`instances.core.devicechain.io`，短名 `dci`）：每次安装一个，声明实例身份和配置。
- **`InstanceConfiguration`**（`instanceconfigurations.core.devicechain.io`，短名 `dcic`）：可保存实例配置文档的资源。定义会被安装，但 `dcctl bootstrap` 不会创建该资源，Operator 也不监视它。每个 Pod 从挂载的实例配置 Secret 读取实例配置。**已弃用：**读取或写入该资源时 API 服务器会发出警告，后续的主版本将删除该定义。

- **`ExecutorEnrollment`**（`executorenrollments.core.devicechain.io`，`dce`）——执行器的唯一注册资源，记录所有者、固定镜像和观察到的能力。
- **`InstanceOperation`**（`instanceoperations.core.devicechain.io`，`dcop`）——不可变的操作请求及其裁决。本 Preview 仅在运行器已连接（`dcctl executor run`）时接受请求，且实例和发行版本必须已获所有者批准。

`Instance` 声明中有两个字段已**弃用**，后续的主版本将删除它们。带有这两个字段的实例不受任何影响：

- `spec.grafanaSSO` 不起作用。Grafana 的登录针对整个集群配置，而不是按实例配置。
- `spec.compact` 由 `spec.size: compact` 取代。**请保留两个字段，不要删除 `compact`。** dcctl 会同时写入两者，仍读取 `compact`，并拒绝 `size` 为 `compact` 但未设置 `compact` 的声明，因此手动删除它会阻止之后的每次初始化和升级。无需任何操作。

Install 是集群级请求，禁止提供 `spec.instance` 和 `spec.instanceUID`。其他动作必须提供
`spec.instance`；Upgrade 和 Teardown 还必须提供 `spec.instanceUID`，Bootstrap 可省略它，
因为目标实例尚不存在。每个请求都必须提供当前的 `spec.enrollmentUID`。终态裁决会在
`status.conditions` 中设置 `Decided=True`，并附上裁决原因。终态的 phase、reason、message
和决定时间不可更改；条件仍可更改，以维护其时间戳。注销仅删除带有
`app.kubernetes.io/managed-by: dcctl-executor` 标签的集群级 RBAC，并使用 UID 前置条件，
同时报告跳过的对象。

[`dcctl install`](./bootstrap.md#install) 将四种定义和控制器一起安装。它们在各方面都是集群范围的：每个集群一份，由其上的所有实例共享，版本跟随集群，而不是某个实例。因此，准备集群的命令也是升级它们的命令。

`dcctl bootstrap` 和 `dcctl upgrade` 只读取定义。集群没有定义，或定义能够识别为来自不同发布版本时，它们会拒绝操作，并指出应运行的安装命令。手动安装的定义没有安装版本记录，因此允许通过，但会提示同一个命令，而不是拒绝。

### 实例状态 {#instance-status}

Operator 根据实例的 Deployment、ReplicaSet 和 Pod 写入 `Instance` 的 `status`。
它会监视这些工作负载的变化，因此状态会随滚动更新而变化。
同一个 Operator 会在命名空间创建后发现新实例。它拥有集群范围内对 Pod 和 ReplicaSet
的 `list` 和 `watch` 权限。监视器只选择带实例标签的对象，状态查询只访问对应实例的命名空间。
Operator 的服务账户可以列出整个集群中的 Pod 和 ReplicaSet，包括完整的 Pod 规约。

| 位置 | 含义 | 写入者 |
|---|---|---|
| `status` | Operator 对工作负载**观察到**的情况 | 仅 Operator |
| 注解（`core.devicechain.io/phase`、`last-applied-by`、`last-applied-at`） | 上次 `dcctl` 运行**意图**或所做的事；即 `OPERATION` 列 | `dcctl` |
| Operator 命名空间中的 `dcctl` Lease | **此刻**谁在操作该集群 | `dcctl` |

`OPERATION` 可以显示 `Upgrading`，同时 `READY` 显示 `True`。工作负载条件来自集群
观测结果。Operator 也会读取已发布的证书日期和告警路由摘要。

| 字段 | 含义 |
|---|---|
| `status.observedGeneration` | 计算此状态所依据的 spec 代数 |
| `status.conditions` | `Ready`、`WorkloadsAvailable`、`RolloutComplete`、`BrokerCertificateValid`、`AlertsRouted`、`Progressing`、`Degraded` 和 `UpgradeInProgress` |
| `status.version.requested` | `spec.imageVersion` |
| `status.version.running` | 从运行中的主容器观测到的镜像标签。有多个标签时为 `mixed`，无法确定版本时为空。 |
| `status.version.runningVersions` | 运行中的主容器所用的去重、排序后的标签，滚动升级期间会同时列出两个版本 |
| `status.areas[]` | 每个已知功能域一项。`enabled` 由配置档和额外功能域决定。`present` 表示 Deployment 是否存在。`ready` 表示所需副本数大于零且所有所需副本均已就绪。Deployment 存在时还会显示副本数、镜像和修订版本，以及能够确定的运行版本。 |
| `status.lastUpgrade` | 最近观测到的版本变更，包含 `from`、`to`、`result` 和参与升级的功能域修订版本。`startedAt` 和 `completedAt` 是观测时间，`completedAt` 在升级进入终态时提供。 |

已启用但缺少 Deployment 的功能域会显示 `enabled: true`、`present: false` 和 `ready: false`。
缺少 Deployment 会阻止实例就绪和升级完成。缩容到零的 Deployment 仍算存在，无需提供可用副本。
条件消息只显示目录中的功能域名称和发行版本号。自定义标签仍可在结构化版本字段中查看。
使用 `kubectl get dci` 查看
`Running` 和 `Progressing` 列，用 `kubectl get dci <名称> -o yaml` 查看完整状态。

工作负载正在收敛时，`Progressing=True` 的原因是 `RolloutInProgress`。为 False 时，
原因为 `RolloutIdle` 或 `ProgressDeadlineExceeded`。`Degraded=True` 表示缺少已启用的
功能域（`AreaMissing`）、工作负载不可用、滚动更新停滞或代理证书过期。`Degraded=False`
的原因为 `NoDegradationObserved`。若某一修订版本完成滚动更新后 Pod 变得不可用，
`Degraded` 会反映可用性下降，`Progressing` 仍为 False。

Operator 观测到版本滚动更新时，`UpgradeInProgress=True` 的原因是 `UpgradeObserved`。
在观测到首次升级之前，仅修改 `spec.imageVersion` 时，此条件仍为 False，原因为
`NoUpgradeObserved`。参与升级的 Deployment 全部收敛且对应 Pod 运行目标版本后，升级成功。
若某个功能域固定在其他版本，升级成功后实例的整体运行版本仍可为 `mixed`。
升级停滞或回滚会将本次尝试标记为 `Failed`。新的修订版本可以发起到同一目标版本的重试。
终态条件的原因为 `UpgradeSucceeded` 或 `UpgradeFailed`。两个服务版本均提供这些字段。

| 条件 | 原因（`reason`） | 状态 | 含义 |
|---|---|---|---|
| `WorkloadsAvailable` | `AllAreasAvailable` | True | 每个需要 Pod 的功能域都有全部 Pod 可用 |
| | `NoWorkloads` | False | 不存在功能域 Deployment（尚未渲染或已被移除），或所有功能域都缩容到零 |
| | `AreaMissing` | False | 某个已启用的功能域缺少 Deployment |
| | `AreaUnavailable` | False | 至少一个功能域需要 Pod 却没有任何可用 Pod |
| | `AreaDegraded` | False | 每个功能域都至少有一个可用 Pod，但至少一个少于所需数量 |
| `RolloutComplete` | `RolloutComplete` | True | 每个 Deployment 都已收敛到当前模板，且运行版本即请求版本 |
| | `NoWorkloads` | False | 不存在功能域 Deployment |
| | `AreaMissing` | False | 已启用的功能域所需的 Deployment 不完整 |
| | `AreaUnavailable` | False | 某个修订版本完成滚动更新后可用性下降 |
| | `RolloutInProgress` | False | 某功能域尚未收敛：仍有旧 Pod，或 Deployment 控制器尚未观察到最新模板 |
| | `ProgressDeadlineExceeded` | False | 某 Deployment 报告其滚动更新已停止推进 |
| | `VersionMismatch` | False | 已收敛，但版本与 `spec.imageVersion` 不同 |
| | `VersionUnknown` | Unknown | 已收敛，但无法从镜像得出运行版本（镜像仅以 digest 固定） |
| `BrokerCertificateValid` | `CertificateValid` | True | 代理的 TLS 证书及其签发机构的有效期都还剩 30 天以上 |
| | `CertificateExpiringSoon` | True | 两者之一将在 30 天内到期；`dcctl upgrade` 会续期证书，但从不续期颁发机构，那需要重建实例 |
| | `CertificateExpired` | False | 两者之一已过期：在证书续期（若是颁发机构，则重建实例）之前，代理会拒绝 TLS 连接 |
| | `CertificateNotPublished` | Unknown | 尚未为该实例发布到期时间（它上次由早于此功能的 `dcctl` 操作） |
| | `CertificateUnreadable` | Unknown | 已发布的到期时间不是 RFC 3339 时间 |
| `Ready` | `Ready` | True | `WorkloadsAvailable` 与 `RolloutComplete` 均为 True，且代理证书未过期 |
| | （第一个非 True 条件的原因） | False / Unknown | |

缺失的工作负载总是带着原因报告，绝不会被当作健康。`Ready` 表示已稳定：滚动更新期间即使 Pod 仍在服务，它也为 False，因此要判断实例是否在提供服务，请读取 `WorkloadsAvailable`。

#### 代理证书到期 {#broker-certificate-expiry}

代理的 TLS 证书有效期为一年，只在 `dcctl upgrade` 运行时、于证书最后 30 天内续期。因此从不升级的实例会在引导一周年时失去代理 TLS，而没有任何提示。`BrokerCertificateValid` 就是 `Instance` 自身上的这个提示。

Operator 无权访问 Secret，所以它不读取证书。`dcctl` 在放置或续期证书时（`dcctl bootstrap` 以及每一次 `dcctl upgrade`，包括没有续期任何东西的那次，因此较旧的实例会在下一次升级时获得）把证书及其签发机构的到期时间发布为 `Instance` 上的两个注解：代理 Secret 中证书的日期，在代理开始提供该证书之后才写入。如果续期重启了代理而重启未完成，则保留较旧的日期，使条件偏向悲观：

| 注解 | 值 |
|---|---|
| `core.devicechain.io/broker-certificate-not-after` | 代理证书的到期时间，RFC 3339，UTC |
| `core.devicechain.io/broker-ca-not-after` | 签发它的证书颁发机构的到期时间 |

Operator 用自己的时钟与这些时间比较，所以即使集群中其他内容都没有变化，条件也会随时间推移而变化：它在每个边界处重新检查，且至少每小时一次。消息中写明日期，因此不会在两次检查之间变化。

`Ready` 只跟随 False 的情况。证书只是临近到期时 `Ready` 保持不变，因为实例仍在提供服务，而因一个可续期的日期就变为未就绪的状态会让读者习惯性地忽略它；证书已过期则意味着到代理的 TLS 失败，这正是 `Ready` 要表达的。`Unknown` 从不改变 `Ready`。如果工作负载同时也不健康，`Ready` 保留工作负载的原因，因为那是最先需要修复的。

启用监控的实例还会得到 `BrokerCertificateExpiringSoon` 与 `BrokerCertificateExpiryCritical` 告警，它们读取的是代理当前正在提供的证书的到期时间，而不是这些注解（参见[告警手册](./observability.md#broker-client-certificates)）。该条件覆盖未启用监控的实例，也是唯一覆盖证书颁发机构的手段。

`Instance` 是受支持的 API。可以新增状态字段、条件类型和原因；不会删除任何内容，也不会改变含义。读取方应将无法识别的条件类型或原因视为 Unknown。

租户**不是**自定义资源。它们是通过实例管理员 API 和 `/admin` 控制台创建的控制平面数据库记录，共享实例服务（参见[多租户](../concepts/multi-tenancy.md)）。

```bash
kubectl get instances      # platform
```

## 实例声明 {#instance-declaration}

`dcctl bootstrap` 为即将构建的实例写入 `Instance` 对象。随后读回对象，并依据读回内容工作，而不是依据生成对象的参数。这让集群，而不是输入命令的机器，成为实例定义的记录来源：

- 所属提供商和集群；
- 运行的配置档和镜像版本；
- 数据库是否从归档恢复；
- 最后写入它的 `dcctl` 构建版本；
- 上次运行试图执行的操作。

因此，另一台机器上的运维人员无需任何本地状态就能读取实例：

```bash
kubectl --context <kube-context> get instances
kubectl --context <kube-context> get instance <id> -o yaml
```

部分规范写入后**不可更改**。集群绑定最重要，因为改写它会使 `dcctl destroy` 指向另一个集群。两层都会拒绝这种编辑：

- CRD 通过验证表达式携带规则，因此 API 服务器会拒绝用 `kubectl` 进行的手动编辑。
- `dcctl` 写入前，会将同样的字段与集群内已有声明比较。

### 恢复策略引用 {#recovery-references}

Instance `v1beta1` 自 v2.0 起弃用，并在整个 v2.x 系列中继续提供服务。请在 Instance 清单中使用 `core.devicechain.io/v1`。Kubernetes 会在 `v1beta1` 请求的响应中返回弃用警告。 Operator 监视 `v1`，它是唯一的存储版本。

两个版本都接受可选的 `spec.recovery.backupPolicyRef` 和 `spec.recovery.escrowPolicyRef`。每个引用包含用于标识某个策略修订版的 `name` 和 `version`。这些字段只记录引用。设置之前，请先安装更新后的 Instance CRD，并使用本版本的 `dcctl`：`dcctl` 重写声明时会保留该块，但上一版本的 `dcctl` 在声明包含 `spec.recovery` 时会拒绝写入声明，包括引导和升级期间的写入。

### 提供方清单与纳管规划（预览）{#provider-inventory}

项目范围的车队提供方支持查询清单和生成纳管计划，双方同意后还可从其控制台[更改实例](#provider-changes)，其 API 契约位于 `/provider/v1/openapi.yaml`。每个清单项报告 `desiredGeneration`、`ready`、`stale`，存在观察结果时还报告 `observedAt` 和 `observationAgeSeconds`。当所声明的代际没有当前的就绪观察结果时，`ready` 为 `Unknown`。标准提供方将超过 45 秒的观察结果视为过期。

规划纳管时，标准提供方支持记录版本与自身构建版本完全一致的 Instance，包括与提供方相同的候选版本。`v1.14.0`、`v1.15.0`、`v1.16.0`、`v1.17.0`、`v1.18.0` 和 `v2.0.0` 早于提供方构建版本时也受支持。对其他版本发起纳管规划请求时，API 返回 HTTP 422，错误代码为 `ReleaseCatalogUnavailable`。如果提供方运行的是候选版本，同一版本系列的其他候选版本及其最终正式版本都会收到此错误。

从 v2.0 开始，预览功能随已签名的 `fleet-provider` 镜像提供。请按照[车队 Chart 安装步骤](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api)启用 HTTPS API。

请求需携带来自提供方所配置签发者的身份令牌，且该身份需要项目授权，例如 `inventory:read` 或 `adoption:plan`。缺少 `sid` 声明的令牌会被拒绝并返回 HTTP 401，自定义验证器的执行者缺少该声明时也一样。授权绑定的是身份的当前化身（incarnation），因此在账户被删除并重建、被禁用后重新启用、在所有位置登出，或其密码或第二因素被设置或重置之后，需要重新授权。变更之前签发的令牌保留其先前的化身，在过期之前仍然有效。

在已接管且就绪的实例上核实本地租户后，使用 `placements:write` 权限向 `/provider/v1/projects/{project}` 下的 `POST /placements` 提交清单中的 `instanceId`、完整的 `binding`、永久平台 `id`、本地 `token` 和观测到的 `https` 与 `mqtt` 地址。如果响应丢失，可凭 `inventory:read` 权限调用 `GET /placements/{id}` 核对，或通过 `GET /placements` 分页查询，将上一页的 `nextAfter` 作为 `after`，用 `limit` 指定页大小。`POST /placements/{id}/retire` 需要 `placements:write` 权限。带有 `retiredAt` 的条目仅供历史查询。操作步骤和限制参见[多个集群中的租户](./many-clusters.md)。

新建租户时，在上述字段中加上 `name`、`tier` 和唯一的 `requestId`，提交到 `POST /placements/reserve`，再由目标实例的操作员执行 `dcctl tenant create`，将本地 `token` 作为 `--id`，并指定 `--name` 和 `--tier`（响应丢失时用 `--resume`）。核实本地租户已启用后，将完全相同的请求体提交到 `POST /placements/confirm` 以发布地址，或用 `POST /placements/{id}/abandon` 放弃未使用的预留。

等待中的预留和使用中的条目都会占用该实例上的本地 `token`。停用条目或放弃预留后即可再次使用该 `token`。请使用新的目录 `id`，新预留还需使用新的 `requestId`。重试原登记或预留请求会返回原来的历史条目。

### 跨实例用量（预览）{#provider-usage}

提供方可以采集每个已注册实例的已封存每日用量，并按实例、租户和月份汇总。每个实例的所有者需要[发布用量数据](./running-as-a-service.md#publishing-usage)，并授权提供方的 Kubernetes 身份读取。之后，集群观察者每十分钟使用读取清单时的同一 kubeconfig 读取数据，并保存在提供方的数据库中；即使实例已不再保留这些数据，提供方仍会保留。

该 kubeconfig 中的端点必须始终指向同一个集群。请勿在此使用指向多个集群的负载均衡器或 DNS 名称。端点切换到另一个集群时，提供方能够发现；但如果端点将每个请求发送到不同的集群，提供方无法发现，可能会把同名实例的用量保存到错误的集群下。

读取用量需要项目授权 `usage:read`。新安装的提供方会将其授予首位管理员。升级不会向任何人授予该权限，提供方现有的管理员也不例外。要将其授予内置账户，请先运行 `dcctl fleet-manager provider resolve --subject <email>`，输出该账户的当前化身（incarnation）。然后运行 [`dcctl fleet-manager provider grant`](../reference/dcctl.md#dcctl-fleet-manager-provider-grant)，并指定 `--permission usage:read`、`--issuer`、`--subject`，以及用 `--incarnation` 指定该化身。对于外部身份提供商的用户，只需运行 `grant`，并省略 `--incarnation`。这两个命令还需要 `--kube-context`、`--plan`、`--escrow`、`--passphrase-file` 和 `--request` ID，每个命令使用一个新的 ID。

在[提供方控制台](./fleet-manager.md#provider-console)中打开你的项目，然后选择**查看用量**。页面显示当月总数、每日图表和实例表格。选择某个实例可查看其租户，选择某个租户可查看其每日用量和更正记录。图表中，缺失的日期以斜线填充，部分实例尚未封存的日期颜色较浅。你可以使用两个按钮将当月数据下载为 CSV。

控制台使用的 API 也可供你自己的工具调用：

| `/provider/v1/projects/{project}` 下的请求 | 返回内容 |
|---|---|
| `GET /usage?month=2027-05` | 按实例和按日汇总的当月用量 |
| `GET /usage/tenants?month=2027-05&cluster=…&instance=…` | 某个实例按租户汇总的当月用量，每页 50 个租户（`limit` 最大为 100）。只要响应中包含 `nextAfter`，就将其作为 `after` 传入以获取下一页 |
| `GET /usage/tenant?month=2027-05&cluster=…&instance=…&tenant=…` | 某个租户的每日用量及更正记录。如果该租户在上述列表中的 `epoch` 不为空，请添加 `&epoch=…`：其 ID 曾被一个已删除的租户使用，不带 `epoch` 时会得到那个租户的数据或 HTTP 404 |
| `GET /usage/export?month=2027-05&rows=month` | CSV，每个租户一行。使用 `rows=day` 时，每个租户每天一行 |

如何理解这些数字：

- 只统计已封存的日期。每个总数都附带 `sealedDays` 和 `missingDays`。没有任何已封存日期时，总数为 `null`；缺失的数字绝不会显示为零。在实例封存并发布之前，昨天的数据显示为缺失。
- 已注册设备数在每天结束时统计，其月度总和为 `registeredDeviceDays`：一台设备在整个六月都处于注册状态，则计为 30。
- 如果实例报告了某一天，而租户当天不在该实例上，则该租户当天的状态为 `absent`，既不是缺失，也不是零。
- 如果实例之后更改了已封存的数字，新数字会替换旧数字，租户的 `corrections` 会同时保留两者。
- 无法读取某个实例时，其最后的数字会保留。`ageSeconds` 是距上次完整采集的时间，`problem` 说明原因：`off`（实例未发布任何数据）、`denied`、`unreachable`、`unverified`（集群有响应，但其注册不是已登记的注册，或未通过验证）或 `damaged`。
- `damaged` 表示部分报告缺失或被拒绝，其余报告已保存。如果报告对应的日期尚未结束、按提供方的时钟其日期在未来，报告包含的租户超过 10,000 个，或该日的租户数将因此超过 100,000 个（包括提供方仍保留的已删除租户），该报告会被拒绝。
- AI 调用、连接器分发和存储字节数列在 `notAvailable` 中，因为实例不会封存这些数据。

实例保留 62 天的数据。如果提供方停止采集的时间更长，中间的日期将一直缺失。实例由其集群 ID 和名称标识，因此，如果将实例恢复到以其他 ID 注册的集群中，它会被计为另一个实例。

在实例上删除租户不会移除提供方已采集的用量。提供方会保留该租户的 ID 及其每日数字和更正记录，以确保过往月份的数据准确。

### 从提供商控制台更改实例（Preview） {#provider-changes}

控制台可以升级实例，也可以启用或禁用其功能区域。仅纳管并不允许这些操作。首先，每个实例执行一次：

1. 在控制台中接受实例的纳管计划。实例页面随后会显示一条 `dcctl executor manage` 命令。
2. 实例所有者在实例所在集群上运行该命令，并启动[运行器](#executor-runner)。
3. 在控制台中，由具有 `management:authorize` 权限的人员确认管理。

所有者可以随时撤回批准。此后，在所有者重新批准之前，提供方无法请求任何更改。

每次更改：

1. 选择更改并进行检查。控制台会说明阻碍因素，例如实例未就绪、所有者未允许该版本或运行器未连接。
2. 提交请求。这需要 `operations:request` 权限。
3. 由另一个人批准，此人需要 `operations:approve` 权限，并在最近五分钟内使用一次性代码登录过。仅使用恢复代码是不够的。如果没有其他人可以批准，
   请求者可在等待一段时间后输入确认短语自行批准。
4. 跟踪更改。控制台会显示当前步骤以及更改的最终结果。

默认情况下，任何人都没有这些权限。请使用 `dcctl fleet-manager provider grant` 授予。

如果更改在 15 分钟内无法发送，则会失败，且未做任何更改。已发送的更改会一直被跟踪，直到实例所在集群报告其结束。
如果提供方无法再获知结果，控制台会予以说明，并保持该更改处于未结束状态。请先检查实例，然后停止跟踪该更改。

控制台本身不持有你的集群的任何凭据。更改由观察集群的进程发送，并且仅当该集群的条目设置了 `"operate": true`，
且其 kubeconfig 具有 `dc-executor-requester` 角色时才会发送。请参阅
[提供方设置说明](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider#changes)。

### 读取 OPERATION 列 {#phase}

`kubectl get instances` 打印 **OPERATION** 列，其值来自声明的 `core.devicechain.io/phase` 注解。`dcctl instances list` 读取同一注解，并在 STATUS 列中用文字显示。该命令仅在引导实例的机器上工作，依据该机器的本地记录。

:::warning 操作表示意图，而不是健康状态
它记录**上次 `dcctl` 运行试图执行的操作**。写入它的流程没有检查任何 Pod，因此 `dcctl instances list` 从不报告 `running`。工作负载是否运行由 **READY** 列表示，它由 Operator 根据 Deployment 计算（参见[实例状态](#instance-status)）。
:::

| OPERATION | `dcctl instances list` STATUS | 含义 |
|---|---|---|
| `Bootstrapping` | `bootstrap started, not finished` | `dcctl bootstrap` 已写入声明，但尚未写入最终阶段。另一个终端中正在正常执行的引导也显示此状态。 |
| `Upgrading` | `upgrade started, not finished` | 相同含义，对应 `dcctl upgrade`。 |
| `Ready` | `declared ready` | 上次引导或升级已完成，不说明当前 Pod 状态。 |
| `Failed` | `last run failed` | 上次引导或升级返回错误。 |
| `Destroying` | ``PART-WAY DESTROYED — re-run `dcctl destroy` `` | `dcctl destroy` 已开始但未完成。它在删除任何内容**之前**写入，因此销毁在之后任何时点被终止都会在此可见。 |
| *（空白）* | `declared, phase not recorded` | 声明由该注解出现之前的 `dcctl` 写入。 |

处理 `Bootstrapping` 或 `Upgrading` 之前，先检查运行是否仍在进行。正常运行结束时会将阶段重写为 `Ready` 或 `Failed`，包括用 Ctrl+C 中断的情况。只有没能写入结束状态的运行才留下这些值，例如机器断电或终端被终止。二者都不会阻止任何操作：`dcctl bootstrap` 和 `dcctl upgrade` 可以直接在其上运行。命令会采取行动的唯一阶段值是 `Destroying`（见[下文](#finalizer)）。

除了阶段之外，还有一个注解会影响行为。`core.devicechain.io/bootstrap-unfinished: "true"` 标记首次引导尚未成功结束的实例。只要该注解仍存在且阶段不是 `Ready`，即使配置文档存在，`dcctl bootstrap` 也会继续运行以完成实例。成功结束的引导或升级会在记录 `Ready` 的同一次写入中移除它。不要手动添加：对于正在运行且阶段不是 `Ready` 的实例，它会允许引导再次执行并覆盖该实例。

显示 `declared, unknown phase "…"` 的行，由比当前列出它的版本更新的 `dcctl` 写入。

`dcctl instances list` 在处理阶段之前还会检查几项情况。每种都有自己的状态文字，而不会显示为健康：

| STATUS | 情况 |
|---|---|
| `PART-WAY DESTROYED` | 来自本机的销毁标记，即使无法连接集群也会显示 |
| `cluster gone — stale local state` | 集群已不存在 |
| `no record — destroy will guess the cluster` | 实例在开始记录集群之前引导创建 |
| `cluster present, no declaration` | 集群存在，但没有声明 |
| `declaration marked for deletion` | 见[下文](#finalizer) |
| `could not check: …` | 探测失败或超时 |

### `kubectl delete instance` 不会完成 {#finalizer}

声明携带 **finalizer**。手动删除会保留对象并将其标记为删除，直到 `dcctl` 清除 finalizer：

```bash
kubectl delete instance prod    # does not return; the object stays, now terminating
```

这是刻意的，保护两个不同方面：

- **实例。** 手动删除声明会使仍在运行的实例成为孤儿：命名空间、数据库、卷和工作负载都还在运行，但集群中没有记录说明它们属于什么。
- **集群绑定。** 不可变规则通过比较对象的新旧版本工作。重新创建的对象没有旧版本可比较，因此先删除再重新应用，会通过两个单独看都合法的步骤重新指向集群绑定。

**`dcctl destroy` 自行清除 finalizer**，作为其在集群中的最后一步：在命名空间消失之后、本地状态移除之前。一般无需手动操作。`destroy` 从不删除集群本身，因此由这一步移除声明。

销毁失败时会刻意留下声明，除非仅在移除本地状态时失败，而当时声明已经消失。保留的声明：

- 仍记录实例所在集群，供重新运行使用；
- 显示 `Destroying` 而不是 `Ready`，让下一个读取者知道拆除正在进行。

:::note 引导和升级会拒绝销毁了一半的实例
对这样的声明运行 `dcctl bootstrap` 或 `dcctl upgrade` 都会拒绝，而不会在半个旧实例上构建半个新实例。要继续拆除，请运行 `dcctl destroy <provider> <id>`。如果确定实例已无任何残留，可用不会销毁任何内容的 `dcctl instances release <id>` 删除声明。
:::

### 移除声明而不销毁任何内容 {#release}

```bash
dcctl instances release <id> --kube-context <kube-context>
```

这会清除 finalizer 并删除声明。**它不销毁任何内容。** 命名空间、数据库、卷和工作负载之后仍在运行，而 `dcctl` 不再有记录说明它们属于什么。因此命令要求你明确确认这正是想要的结果。它之所以存在，是因为负责移除 finalizer 的工具消失时，否则集群会留下无人能够删除的对象。

它首先检查集群的 DeviceChain Operator。如果集群的 Operator 不是当前 `dcctl` 所对应的版本，命令会拒绝执行：请使用与集群匹配的 `dcctl` 执行释放，或传入 `--force` 在警告后继续释放。完全没有 Operator 的集群会被放行，因为这正是该命令的用途。它只修改 finalizer 列表（使用 patch，而不是更新整个声明），因此需要对 `instances.core.devicechain.io` 的 `get`、`patch` 和 `delete` 权限，以及对 `customresourcedefinitions` 的 `get` 权限。

命令会打印即将执行的操作，并要求再次输入实例名称；脚本使用时可用 `--yes` 跳过提示。任何未引导该实例的机器都需要 `--kube-context`，因为它告诉 `dcctl` 哪个集群保存声明。

要移除**实例**，请运行 `dcctl destroy`。

## 职责分离 {#separation-of-concerns}

DeviceChain 刻意将每层交给一个工具：

| 层 | 工具 | 职责 |
|---|---|---|
| 基础设施 | **OpenTofu** | NATS、TimescaleDB、命名空间、入口、TLS |
| 工作负载 | **Helm Chart** | Deployment、Service 和各功能域配置 ConfigMap |
| 生命周期 | **Operator** | 监视 `Instance` 资源及其 Deployment，并写入观察到的[状态](#instance-status)；按恢复窗口清理卷快照基础备份 |
| 实例身份与配置 | **`dcctl`** | 写入 `Instance` 声明及工作负载挂载的实例配置 Secret |
| 业务配置 | 实例管理员 API / `/admin` 控制台，以及每个租户自己的 API / 控制台 | 租户及各租户自己的设置（例如品牌） |

各层在不同时间运行：

- **OpenTofu** 在安装集群时运行（`dcctl install`，配置所有实例共享的前提组件），也在引导实例时运行（配置该实例自己的消息代理和事件存储）。
- **`dcctl install`** 还会应用 Operator 及其定义，使用嵌入 CLI 的清单，而不通过其他两层。
- **Chart** 渲染工作负载。
- **Operator** 监视 `Instance` 资源和实例的 Deployment（写入的内容参见[实例状态](#instance-status)）。

集群引导从不放在应用或 Operator 代码中，而是基础设施层的工作。OpenTofu 模块位于 [`deploy/opentofu`](https://github.com/devicechain-io/devicechain/tree/main/deploy/opentofu)。它们为数据库层配置保留保护，使数据库能在应用拆除后继续存在（参见[发布与升级](./releases-and-upgrades.md#data-durability)）。
