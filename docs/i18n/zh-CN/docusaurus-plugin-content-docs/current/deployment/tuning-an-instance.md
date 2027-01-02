---
sidebar_position: 10.5
title: 调优实例
---

# 调优实例 {#tuning-an-instance}

:::note 容量数据假定故障关闭确认处于关闭状态
[实测吞吐量](./bootstrap.md#measured-throughput)中的数据均在[MQTT 故障关闭确认](./observability.md#mqtt-fail-closed)关闭（默认值）时测得。若不启用它，持续的 MQTT 过载一旦超出捕获流的余量，就会丢弃已确认的最旧事件（一项[已接受的缺口](../concepts/security-model.md#accepted-gaps)）。如果这对你很重要，请用 `--mqtt-fail-closed` 启用它，并把规模定在其较低的上限之下。
:::

你可以用一个 values 文件来调优实例：副本数、CPU 和内存、某个区域自身的配置。通过 `--values` 把它交给 `dcctl bootstrap` 或 `dcctl upgrade`，`dcctl` 会**把它记录在实例上**，此后每次 `dcctl upgrade` 都会自动再次应用，无需你重复指定。没有这条记录，升级会根据实例的声明重新生成其设置，你的调优就会被还原。

```yaml title="tuning.yaml"
functionalAreas:
  device-management:
    replicas: 3
    resources:
      limits:
        cpu: "3"
  event-sources:
    config:
      capture:
        publishWindow: 512
```

```bash
# 在 bootstrap 时
dcctl bootstrap local my-instance --values tuning.yaml

# 对运行中的实例
dcctl upgrade local my-instance --values tuning.yaml

# 之后每次升级都会继续应用，无需重复
dcctl upgrade local my-instance --version <new-version>
```

## Ingest metering {#ingest-metering}

要减少平台短暂停顿后对租户合规流量的丢弃，可以选择启用带延迟补偿额度的计量方式。
默认值仍为 `legacy`。`lagCredit` 尚未经过生产规模的验证。请将以下设置添加到调优文件中。

```yaml title="tuning.yaml"
eventSources:
  ingestMetering: lagCredit
```

使用 `dcctl upgrade <provider> <instance> --values tuning.yaml` 应用该设置。请在将
event-sources 升级到 v1.4 后启用。旧版本会拒绝此模式。chart 会在
event-sources Pod 上设置 `EVENT_SOURCES_INGEST_METERING`。这不是 `instance.config` 或
`functionalAreas.event-sources.config` 下的键。未知模式会被拒绝。要恢复以前的计量方式，
将值改为 `legacy` 并再次应用覆盖层。之后的 dcctl 升级会保留已记录的覆盖层。

准入控制分别测量平台消息代理的捕获流和存储流的读取延迟。新到的网关流量、外部 MQTT
和代理在线状态消息共享按 Pod 时钟计算的额度；HTTP 和入站集成保留现有的独立限流器。
消息数和解码后读数的上限仍然适用，争用导致的丢弃和[每副本限制](../concepts/governance.md#per-replica)
也仍然适用。这不会改变 MQTT 确认保证：确认后被丢弃的消息会丢失。

补偿额度最多覆盖租户突发额度所允许的时间（`burst / rate`），上限为五秒。它不能覆盖任意
长的中断，也不允许持续超过上限的速率。代理时钟修正的上限为两秒。若 Pod 在停顿期间启动，
且尚未获知代理时钟偏移，当代理时钟超前时，它仍可能给予不足的补偿额度；请保持节点时钟
同步。在[摄取监控](./observability.md#external-mqtt-owner)中观察读取延迟、追加时间偏差和
丢弃原因，并使用 [IngestShedBeyondLagCredit](./alert-runbook.md#ingestshedbeyondlagcredit)
和 [IngestAppendSkewLarge](./alert-runbook.md#ingestappendskewlarge) 处置手册。

## 覆盖层如何与 dcctl 设置的值组合 {#precedence}

共三层，后一层覆盖前一层：

1. chart 的默认值。
2. `dcctl` 根据实例声明计算出的值：镜像、凭据、端点、配置档和区域，以及 `--compact` 或 `--ha` 这类预设所隐含的规模设置。
3. 你的覆盖层。

映射按键逐项合并，因此你只需写出想更改的键。列表或单个值会替换其下的内容。重复使用 `--values` 可叠加多个文件，后面的文件优先。

覆盖层应用于 chart 渲染实例配置时所用的同一份值，因此像 `shutdownDrainSeconds` 这样的设置既会到达 Pod，也会进入配置文档。

## 可以设置什么 {#tunable}

下表列出了常用的覆盖设置。`dcctl` 还接受另外一些设置，例如 `claimReadinessCensus.enabled`、`buildingsPreview.enabled` 和 `usageReports`。凡是它不接受的设置，都会被拒绝。

| 值 | 控制内容 |
| --- | --- |
| `replicas`、`rollingUpdate`、`terminationGracePeriodSeconds`、`nodeLossTolerationSeconds`、`shutdownDrainSeconds`、`podDisruptionBudget`、`startupProbe`、`livenessProbe` | 所有区域的规模与滚动更新 |
| `resources`、`useMeasuredRequests`、`goMemLimitPercent`、`gogc`、`goMemLimit` | 所有区域的 CPU、内存以及 Go 的内存行为 |
| `functionalAreas.<area>.replicas`、`.strategy`、`.resources`、`.measuredRequests`、`.goMemLimitPercent`、`.memoryLimitFloor`、`.memoryLimitFloorWithEnvelopes`、`.gogc`、`.goMemLimit`、`.avoidEventStorePrimary`、`.eventPathSpread` | 同上，但只针对一个区域 |
| `functionalAreas.<area>.config` | 该区域自身的配置。未知的键会使服务在启动时停止 |
| `functionalAreas.user-management.serviceTokenCeilingMode` | `enforce`（默认）或 `observe`：user-management 对超出调用方上限的共享密钥服务令牌请求是仅记录还是拒绝（区域绑定签发始终拒绝；见 [生产环境加固](./production-hardening.md#service-token-ceiling)）。仅适用于 user-management |
| `functionalAreas.user-management.unscopedClientCredentials` | 供 v1.18 user-management Pod 使用的过渡设置。设为 `enforce` 可在滚动升级期间拒绝指定资源却未提供作用域的请求。v2.0 Pod 始终以 `invalid_scope` 拒绝此类请求。更早版本的 Pod 会忽略此设置。Chart 仅在 user-management 的此路径接受 `observe` 和 `enforce`。 |
| `functionalAreas.device-management.evidenceSpoolMiB` | 签名的批量变更证据下载在其中暂存的临时卷大小，单位 MiB（288 到 65536，默认 320）。仅适用于 device-management |
| `functionalAreas.event-management.parquetExport.enabled` | [Parquet 导出](./parquet-export.md)（预览版），默认关闭。等所有 event-management Pod 都支持后，再单独升级一次以启用导出。 |
| `functionalAreas.event-management.parquetExport.hosts` | 填写完整的 HTTPS 主机名，可附带端口。启用时至少填写一个。省略协议、路径和通配符。默认为 `[]`。 |
| `functionalAreas.dashboard-management.shareLinks.tenants` | 允许使用仪表板公开分享链接的租户令牌列表。为空（默认）时保持关闭。仅在升级到引入该功能的版本已在所有 Pod 上完成后再开启。仅适用于 dashboard-management |
| `functionalAreas.dashboard-management.shareLinks.epoch` | 分享链接的密钥纪元，由 1 到 16 个 `0-9` 和 `a-z` 字符组成，需加引号。为空（默认）等同于 `"1"`。设置新值会使此前签发的所有链接失效，这是[恢复备份后](../user-guide/dashboards.md#public-dashboard-share-links)要执行的步骤。仅限 dashboard-management |
| `functionalAreas.<area>.profiler.enabled`、`.blockRate`、`.mutexFraction` | 诊断用的性能分析监听器，默认关闭（见 [可观测性](./observability.md)）。其 `address` 不可调整 |
| `frontend.replicas`、`frontend.resources` | 控制台的 Pod |
| `metrics.alerts`、`metrics.grafanaDashboards` | 告警规则和仪表板 |
| `ingress.gateway.className`、`ingress.gateway.annotations`、`networkPolicy.additionalAllowedCidrs`、`serviceAccount.annotations` | 入口如何对外提供，以及谁可以访问 Pod |
| `mqttExposure.loadBalancer` | MQTT 负载均衡器的云相关设置，例如内部负载均衡器和允许的来源范围 |
| `instance.config.infrastructure.nats.streamDesignRate`、`.streamRunwayMinutes`、`.streamMaxBytes`、`.streamMaxBytesCold`、`.streamMaxMsgs` | 事件流按其预留的中断缓冲时间，以及字节和消息数上限。写入任何内容之前，会用代理的卷检查预留量 |
| `instance.config.infrastructure.nats.mqttDeviceUplinks` | 可选的 MQTT 原始载荷上行。通过 `--mqtt-device-uplinks` 记录的选择优先；新的覆盖层若与之冲突会被拒绝。请用该标志更改已记录的选择 |
| `instance.config.infrastructure.tracing` | 分布式追踪（OpenTelemetry），默认关闭；参见[可观测性](./observability.md)。请在版本滚动发布完成后，通过一次独立升级启用：早期版本的 Pod 会拒绝此键 |
| `zones3dPreview.enabled` | 是否允许保存棱柱和走廊区域（预览），默认关闭；参见[地理围栏](../concepts/geofencing.md)。请在所有 Pod 都运行包含该功能的版本后，通过一次独立升级启用 |
| `areas3dPreview.enabled` | 是否允许保存带高度范围的围栏和局部坐标系中的长方体，以及穿越门规则（预览），默认关闭；参见[地理围栏](../concepts/geofencing.md#height-range)。请在所有 Pod 都运行 v2.1 或更高版本后，通过一次独立升级启用 |
| `buildingsPreview.enabled` | 是否提供建筑模型：楼层平面图、放置在其中的设备以及楼层图片（预览），默认关闭。启用后，device-management 有权列出实例命名空间中的 Pod。device-management 也会使用实例的对象存储，因此如果对象存储位于 ReadWriteOnce 卷上，使用它的所有 Pod 必须位于同一节点。请在所有 Pod 都运行包含该功能的版本后，通过一次独立升级启用 |
| `buildingsPreview.v2Writes` | 是否允许保存和发布多楼层的建筑平面图（预览），默认关闭。需要同时设置 `buildingsPreview.enabled: true`，否则升级会被拒绝。请在之后的另一次独立升级中启用；参见[启用建筑功能](../user-guide/buildings.md#enable) |
| `buildingsPreview.v3Writes` | 是否允许保存和发布包含机械设备的建筑平面图（预览），默认关闭。需要同时设置 `buildingsPreview.v2Writes: true`，否则升级会被拒绝。请在之后的另一次独立升级中启用；参见[机械设备](../user-guide/buildings.md#equipment) |
| `buildingsPreview.roomFences` | 是否允许告警规则使用建筑平面图中的房间（预览），默认关闭。需要同时设置 `buildingsPreview.v3Writes: true` 和 `zones3dPreview.enabled: true`，否则升级会被拒绝。请在所有 Pod 都运行包含该功能的版本后，在之后的另一次独立升级中启用；参见[房间告警](../user-guide/buildings.md#room-alarms) |
| `intentExecutionPreview.enabled` | 是否允许已批准的意图更改设备（预览），默认关闭；租户管理员也必须允许，参见[允许一个已批准的意图执行](../guides/intents.md#acting-intents)。请在所有 device-management 和 automation Pod 都运行 v2.1 或更高版本后，通过一次独立升级启用 |
| `fleetMembershipPreview.enabled` | 是否允许执行 `groups.membership` [批量变更](../guides/bulk-changes.md)（预览），默认关闭。请在所有 device-management Pod 都运行 v2.0 或更高版本后，通过一次独立升级启用 |
| `delegatedAlarmAckPreview.enabled` | 是否允许客户的成员提出[告警确认](../reference/graphql-api.md)并由另一人批准（预览），默认关闭。请在所有 user-management 和 device-management Pod 都运行 v2.0 或更高版本后，通过一次独立升级启用 |
| `outcomeIntentsPreview.enabled` | 结果意图（预览版）默认关闭。所有 automation 和 device-management Pod 都升级到 v2.2 或更高版本，且已启用可执行操作的意图后，才能开启。它们需要[自动化区域](./automation-area.md#enable)，并且每个租户还必须[允许审核](../guides/intents.md#intent-promotion-review)。关闭后，有效许可会在大约五分钟内终止。请至少等待这段时间后再重新开启，否则已启动的结果意图可能会继续执行，而无需重新审核和启动。已发送的更改仍可能生效。 |
| `instance.config.infrastructure.messaging.envelopes.resolved`、`.inbound`、`.inboundLingerMillis` | 事件是否以信封形式写入，默认关闭 |
| `instance.config.infrastructure.tokenAudience.enforcement`、`.unscopedClientCredentials`、`.externalResources` | 令牌受众始终强制执行。enforcement 应未设置或为 `enforce`；`v1.4` 拒绝 `observe`。如果在这里设置 `unscopedClientCredentials`，只能用 `observe`。`externalResources` 列出平台外的资源服务器。chart 会派生 `areaBaseUrl` 和 `mcpResources`。 |
| `instance.config.infrastructure.mcp.commandProposals` | 固定设置，默认关闭。启用代理命令提案（Preview）。请在版本滚动部署全部完成后，通过单独的一次升级启用：较早版本的 Pod 会拒绝此配置键。关闭时，command-delivery 拒绝命令提案和批准；拒绝提案、读取、过期清理及代理终止路径仍正常工作，且 MCP 仅在此设置开启时提供 `propose_command`。 |
| `automationPackagesPreview.enabled` | 是否允许将已发布配置文件的告警规则导出为文件，并将该文件应用到另一个配置文件（预览），默认关闭。请在所有 Pod 都运行包含该功能的版本后启用 |
| `consoleAssistantPreview.enabled` | 租户是否可以开启只读的控制台助手（预览），默认关闭。由租户管理员为本租户开启。请在所有 ai-inference 和 user-management Pod 都运行 v2.3 或更高版本后，通过一次独立升级启用 |
| `consoleAssistantProposalsPreview.enabled` | 成员是否可以从助手的回答中提议确认告警，再由另一人批准（预览），默认关闭。在所有 user-management 和 device-management Pod 都运行包含该功能的版本之前，请保持关闭，之后通过一次独立升级启用。关闭时，助手仍可回答问题 |
| `gatewayConfigPreview.enabled` | device-management 是否通过设备所分配的网关下发该设备的配置（预览），默认关闭。在所有 Pod 和所有参与的边缘代理都运行包含该功能的版本之前，请保持关闭。之后通过一次独立升级启用，再在边缘代理上设置 `childConfiguration`。启用后会新增 `gateway-desired` 流，它在每台持有副本的代理服务器上预留 128 MiB 的 JetStream 存储（使用 `--compact` 时为 16 MiB）：[容量表](./observability.md)中每秒 10,000 个事件的一行此时需要 23Gi。再次关闭后，该流及其预留会保留 |
| `liveAveragesPreview.enabled` | 是否可以发布其计算指标按时间窗口求平均值的配置文件（预览），默认关闭。请在所有 Pod 都运行 v2.2 或更高版本后，通过一次单独的升级启用：只要仍有旧版本 Pod 在运行，或消息代理的存储卷容纳不下它新增的流（最多 1 GiB），`dcctl upgrade` 就会拒绝启用。关闭后会拒绝下一次发布；已发布的平均值继续运行，该流及其预留也会保留 |
| `eventSources.ingestMetering` | 可选的带延迟补偿额度的摄取计量；参见 [Ingest metering](#ingest-metering)。默认值为 `legacy` |
| `eventSources.deviceHttps` | 供[带客户端证书的设备](../guides/device-x509.md#https)使用的 HTTPS 地址（预览）：开启它的 TLS Secret，以及其负载均衡器的注解和允许的来源范围。默认关闭 |
| `brokerAdmin.allowCeilingShrink` | 允许一次升级把某个流的上限降到其现有内容以下。仅在该次升级时设置，之后移除 |

`functionalAreas.event-management.replicas` 虽然属于可调优区域，但它本身不可调：它由 `--ha` 设置，事件存储的连接预留量正是按它来确定的。

可调优子树中的某些值同样会被拒绝，因为它们是安全开关或连接配置，而不是容量参数：

- 在区域的 `config` 中：`deviceAuthMode`（device-management）、`auth` 块（user-management）、`resourceUrl` 和 `issuerUrl`（mcp）、`updates.allowUnverifiedArtifacts` 和 `updates.downloadBaseURL`（update-management）、`eventSources`（event-sources）、`sources`（sparkplug-ingest）、任何区域的 `tsdbConfiguration`，以及 `rdbConfiguration.sqlDebug`。键的匹配不区分大小写，与服务读取它们的方式一致。
- `ingress.className`、`ingress.annotations`、`ingress.uploadMaxBodySize` 和 `ingress.legacy` 已不存在：Chart 不再生成 Ingress 对象。在某次运行中为它们输入的值会被拒绝；实例之前已记录的值则被丢弃并给出警告。

`serviceAccount.annotations` 是允许的，因为 s3 对象存储的云身份（workload identity，或服务账号的 IAM 角色）正是在这里绑定的。实例的所有服务 Pod 共用这个服务账号，因此在这里绑定的角色它们全都持有：授予的权限不要超过存储桶所需。

`dcctl` 拥有的一切都会被拒绝：镜像与版本、凭据和密钥库根密钥、代理与数据库端点、入口主机和 TLS、配置档和区域集合（由 `dcctl enable-area` 更改）、对象存储设置、安全上下文，以及 `dcctl` 自行在版本之间延续的 LwM2M 设置。这里刻意采用允许列表：chart 在后续版本中新增的值，在被加入此列表之前一直会被拒绝，而不会意外变成可设置。

拒绝信息会在任何更改发生之前，列出每一个违规的键及其所在文件：

```text
--values tuning.yaml sets values dcctl does not let an overlay set, so nothing has been changed:
  image.tag: this is not an operator-tunable value: dcctl or the chart owns it (images, credentials, endpoints, exposure, the area set, security contexts)
```

在应用任何内容之前，覆盖层还会对照 chart 的 values 模式进行校验，并与实例的其他值一起渲染。类型错误的值、超过上限的请求量，或 chart 拒绝的组合，都会使本次运行在未做任何更改的情况下停止。

## 事件库容量规划 {#event-store-sizing}

事件存储卷随流量增长，请按以下数量规划容量。

- **每个已存储事件的字节数。** 以**每个已存储事件 756 字节**作为规范容量基准：
  包含 `events` 和 `measurements` 两张表及其索引，压缩前，在 Google Kubernetes Engine（GKE）
  上实测。该数字涵盖一个事件及其一行测量数据。GKE 第 31 轮测得 756 B，第 32 轮测得 755 B；
  规划时使用 756 B。它不包含预写日志（WAL），后者需要在同一卷上另留空间。
  事件存储按 `event-management` 配置中的 `lifecycle.compressAfterDays`（默认 7 天）无损压缩
  较旧的分块。近期窗口按未压缩数据规划，较旧数据的压缩收益应先实测再计入。
- **额外测量行。** 适用于配置文件的每个[计算指标](../user-guide/calculated-metrics.md)
  每次读数增加一行测量数据，而不是另一个完整事件。请实测你的数据每增加一行测量数据所需的字节数，
  并单独计入；756 B 不能确定这项增量。层级上限 `calculatedMetricsPerProfile` 默认为 8，
  最大为 32（0 表示关闭）；实际成本取决于使用的公式。
- **保留期。** `lifecycle.retentionDays` 默认为 0，即永久保留。长期运行时请设置保留窗口，
  并分别计算该保留期内的已压缩历史数据和未压缩窗口。
  图表使用的每分钟测量聚合也会随之过期，但会多保留一个分块间隔（向上取整到天）。

未压缩基础数据所需空间为：每秒事件数 × 756 B × 86,400 秒 × 天数。
每秒 10,000 个事件时：10,000 × 756 × 86,400 = 653,184,000,000 B，约 **653 GB/天**；
七天为 4,572,288,000,000 B，约 **4.57 TB**（十进制单位）。
还需加上计算指标的额外测量行和已压缩历史数据。卷容量应留出四分之一供 WAL、维护和增长使用；
如果配置的 WAL 预算需要更多空间，请增加这部分预留。

事件列表读取在 60 秒后停止（作用域受限的调用者指定锚点时为 15 秒）；对于大量历史数据，请缩小时间范围或按设备筛选，以免每页的精确计数耗尽时限。

三条告警按你希望收到的顺序监视该卷：`DatabaseVolumeFillsWithinDay`（将在 24 小时内写满）、
`DatabaseVolumeFillingFast`（一小时内）和 `DatabaseVolumeCritical`（已满 95%）。如果数据库仍然停止写入，
`EventStoreRefusingWrites` 会触发，`event-management` 会保留无法存储的事件而不是丢弃它们
（见[事件库无法写入时](./observability.md#event-store-down)）。

### 较高速率下的检查点、分块大小与压缩 {#event-store-checkpoints}

当速率超过每秒几千次读数后，三项设置决定事件库的表现。

- **检查点。** 检查点之后对每个页面的第一次修改，都会把整个 8 KB 页面写入预写日志，因此检查点
  过于频繁会成倍放大日志量。事件库记录压缩后的页面镜像（`wal_compression = lz4`），并把
  `checkpoint_timeout` 设为 15 分钟、`max_wal_size` 设为卷容量的五分之一（默认 32Gi 时为
  6.4 GiB），因此每秒接收几千次读数的事件库按时钟做检查点，而不是日志一满就做。两者都通过重新加载
  生效，无需重启。代价是崩溃恢复：非正常停止后，数据库会重放自上一次检查点以来写入的日志，最多
  约 30 分钟的量，因为检查点会分散在其间隔的大部分时间内完成。为更高速率规划事件库时，请同时调高 `timescale_max_wal_size_mib` 并调低
  `timescale_checkpoint_timeout`：要让检查点保持按时钟触发，`max_wal_size` 至少应为每个检查点
  间隔内所写日志量的三倍。日志位于数据卷上，所以这个数值必须能放进数据卷。
  **规划规则。** 当自上一次检查点以来写入的日志达到约 `max_wal_size` / (1 +
  `checkpoint_completion_target`)（大致是 `max_wal_size` 除以 1.9）时，Postgres 会在计时器之前就请求
  检查点。要让事件库的检查点保持按时钟触发，请把 `max_wal_size` 设为至少 1.9 ×
  `checkpoint_timeout`（默认 900 秒）× 日志速率（字节每秒）。请在你自己的事件库上测量该速率
  （用 `pg_stat_wal` 的 `wal_bytes` 在测量窗口内的增量除以窗口时长，单位为秒），它取决于行宽和索引。GKE 基准测试中的实例：
  在测试所用的 13 GiB 上限下，事件库在每秒 8,000 个 MQTT 事件（日志 9.4 MB/s）时按时钟做检查点，但在
  每秒 12,000 个（15.3 MB/s）时会提前请求检查点，而不是等待计时器，因为 15 MB/s 不到八分钟就会写出
  约 7 GB。这里的 MB/s 指每秒 10^6 字节。按 15.3 MB/s，该规则给出 1.9 × 900 × 15.3 MB/s = 26.2 GB，即
  24.4 GiB，因此在每秒 12,000 个时设为约 25 GiB。把实测速率按比例放大到每秒 20,000 个（约
  25.5 MB/s）得到约 40.6 GiB，即约 41 GiB；后一个数字是外推而非实测。两种情况都请向上取整，并测量你
  自己的速率。日志位于数据卷上，因此
  规划卷容量时除数据外还要容纳这个上限。上文的三倍是在此最小值之上应保留的余量。
  这些设置只调优事件库。关系型数据库保持自己的默认值（`max_wal_size` 为 1 GB，`checkpoint_timeout`
  为 5 分钟）；同一次基准测试中它在每个 7.5 分钟窗口内请求了 3 到 6 次检查点，日志速率为
  4.5 到 7 MB/s，这在它身上属于预期，并不表示事件库的调优有问题。
  升级时，这一设置也会按现有卷的当前大小应用到已有的事件库。如果该卷已接近写满，请
  运行 `dcctl upgrade local my-instance --event-store-max-wal-mib 1024`，以保留原来的 1 GiB（请把 `local` 和 `my-instance` 替换为你的提供方和实例名；使用 OpenTofu 时，把 `timescale_max_wal_size_mib` 设为 1024）。
- **分块间隔。** `lifecycle.chunkIntervalHours` 默认为 24，且只影响修改之后创建的分块。写入期间，
  分块的索引应能放进内存，活跃分块的索引应能放进数据库内存的约四分之一。每秒 1,000 次读数时，
  一个按天的分块有几十 GB，默认值是合适的；达到每秒 10,000 次及以上时，请使用 1 到 6 小时。
- **压缩延迟。** `lifecycle.compressAfterDays` 默认为 7，即保留一周未压缩的数据。每秒 10,000 次
  读数时，这是数 TB 的热数据。如果你不读取一两天之前的原始数据，请把它设为 1，并据此规划卷容量。

### 在线扩卷 {#event-store-expand}

在允许卷扩容的 StorageClass 上，提高事件库 Cluster 的容量。数据库算子会就地调整每个实例的卷声明，无需重启：

```bash
kubectl -n <instance namespace> patch cluster dc-tsdb --type merge \
  -p '{"spec":{"storage":{"size":"48Gi"}}}'
kubectl -n <instance namespace> get pvc -w
```

如果数据库 Pod 已因磁盘写满而反复崩溃重启，请在其卷声明扩容后删除该 Pod，让它在更大的文件系统上重启。
随后被保留的事件及其后的积压会入库，告警也会随空闲比例上升而恢复。还要把安装时 OpenTofu 配置中的 `timescale_storage` 设为新容量。Cluster 由该值应用：只要配置值不变，Helm 的三方合并就会保留手工修改的容量；配置值更小会让数据库算子拒绝缩容并使直接应用失败（`dcctl upgrade` 本身会保留卷当前的容量，不会缩小它）；灾难恢复重建则会回到配置的容量。如果 StorageClass 不支持扩容，就无法扩大卷。此时只能缩短保留期（删除分块时会释放空间），或将数据恢复到更大的集群中。

### 调整容量没有传到卷上时 {#event-store-expand-pvc}

数据库算子只有在协调 Cluster 时才会把新的 `spec.storage.size` 应用到卷声明上，而不健康的 Cluster 可能
不会协调。在促成这些说明的卷写满事件中，两个备库都因 `No space left on device` 反复崩溃，修改
Cluster 约三分钟内没有改变卷声明；直接修改卷声明则生效。如果修改 Cluster 几分钟后 `kubectl get
pvc` 仍显示旧容量，请自行扩容卷声明。关系型数据库（Cluster `dc-rdb`，卷声明 `dc-rdb-N`）同样适用，
除事件库外，`DatabaseVolumeFillingUp`、`DatabaseVolumeAlmostFull` 和 `DatabaseVolumeCritical`
也在监控它。

1. 确认 StorageClass 允许扩容。否则修改会被拒绝，只剩缩短保留期（分块被删除时会释放空间）或恢复到更大的集群这两条路：

   ```bash
   kubectl -n <实例命名空间> get pvc dc-tsdb-1 -o jsonpath='{.spec.storageClassName}{"\n"}'
   kubectl get storageclass <该类> -o jsonpath='{.allowVolumeExpansion}{"\n"}'   # 必须输出 true
   ```

2. 把该 Cluster 的每个卷声明改为同一容量（`dc-tsdb-1`、`dc-tsdb-2`、`dc-tsdb-3`）。卷声明只能增大：

   ```bash
   for pvc in dc-tsdb-1 dc-tsdb-2 dc-tsdb-3; do
     kubectl -n <实例命名空间> patch pvc "$pvc" --type merge \
       -p '{"spec":{"resources":{"requests":{"storage":"48Gi"}}}}'
   done
   ```

3. 让 Cluster 的 `spec.storage.size` 和 `timescale_storage` 设置保持同一容量（见上文），使算子和下一次
   应用与你的操作一致。

确认完成之前请验证：

- `kubectl -n <实例命名空间> get pvc` 在每个成员的 `CAPACITY` 列显示新容量。卷声明若停留在
  `FileSystemResizePending` 状态，会在其 Pod 重启时扩容文件系统：删除该 Pod，一次一个成员，等它恢复就绪后再处理下一个，主库最后。
- 在数据库容器内执行 `df -h`（`kubectl -n <实例命名空间> exec dc-tsdb-1 -c postgres --
  df -h /var/lib/postgresql/data`）显示更大的文件系统。
- 告警会随空闲比例上升而恢复：先是 `DatabaseVolumeCritical` 和 `DatabaseVolumeAlmostFull`，然后是
  `DatabaseVolumeFillingFast` 和 `DatabaseVolumeFillsWithinDay`。待备库重启、`event-management`
  存下所保留的事件后，`CNPGClusterNotReady` 和 `EventStoreRefusingWrites` 恢复；`resolved-events`
  上的积压排空后，`JetStreamDurableFallingBehind` 恢复。在那次事件中，卷扩容后积压约 70 秒排空，
  每个事件都恰好存储一次。

## 副本数与数据库的连接预算 {#connections}

每个实例的数据库登录账号被限制为其服务能够打开的连接数：每个 Pod 一个完整的连接池，并为滚动更新预留一倍。覆盖层如果提高了使用关系型数据库的区域的副本数，或该区域的连接池（`functionalAreas.<area>.config.rdbConfiguration.maxOpenConnections`），这个上限也会随之提高，`dcctl` 会在做任何更改之前向共享数据库申请更大的上限。如果集群的连接预算无法满足，本次运行会在未做任何更改的情况下停止：降低覆盖层中的值，或重新运行安装该集群时使用的 `dcctl install`，并加上取值更大的 `--max-connections`（例如 `dcctl install local --max-connections 1000`；如果集群安装时用了 `--kube-context`、`--ha` 或 `--compact`，也要一并带上）来提高预算。移除覆盖层会归还这些连接。

## 更改或移除覆盖层 {#changing}

`dcctl upgrade` 上的 `--values` 会**整体替换**已记录的覆盖层，而不是与之合并。要增加一个键，请把它与已有的键一起写进文件。要移除覆盖层、让实例回到 `dcctl` 计算的值：

```bash
dcctl upgrade local my-instance --reset-values
```

`--values` 与 `--reset-values` 不能同时使用。`dcctl enable-area`，以及两个标志都没有给出的升级，会原样保留已记录的覆盖层。

## 先看会有什么变化 {#dry-run}

`--dry-run` 会打印已记录的覆盖层与本次运行结束后的覆盖层之间的差异：

```text
  Overlay: changes to the recorded tuning:
    ~ functionalAreas.device-management.replicas: 3 -> 4
    + gogc: 400
    - functionalAreas.device-state.replicas: 2
[dry-run] would record the values overlay in the instance declaration
```

`+` 表示新增，`-` 表示移除，`~` 表示更改。

## 覆盖层保存在哪里 {#where}

覆盖层保存在集群内实例的声明上，注解名为 `core.devicechain.io/values-overlay`。任何能访问该集群的机器升级时都会用到它；不会在执行 bootstrap 的那台机器上留下文件。销毁实例会一并将其移除。

任何能读取实例声明的人都能读取覆盖层。它不能设置凭据，但区域的 `config` 是自由格式，因此请不要在其中放入机密。

## 升级拒绝已记录的覆盖层时 {#stale}

新版本可能重命名某个值，或收紧其可接受的范围。升级会在更改任何内容之前，对照目标版本检查已记录的覆盖层，不再适用时会点名相关的键并停止。可用 `--values <修正后的文件>` 修正，或用 `--reset-values` 移除。

如果完全无法读取已记录的覆盖层，升级时两个标志都不传就会停止，以免在缺少覆盖层的情况下继续升级。传入 `--values` 或 `--reset-values` 即可替换原记录。

## 应用它会发生什么 {#rollout}

覆盖层与其他所有设置经由同一个发布版本应用，因此改变 Pod 设置或某区域 `config` 的更改会滚动该区域的 Pod；运行中的 Pod 不会重新读取它。会在服务之间转移负载的调优，例如事件路径上的副本数，建议先用 `--dry-run` 演练，并在实例空闲时再推出。
