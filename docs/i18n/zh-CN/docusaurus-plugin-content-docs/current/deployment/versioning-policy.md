---
sidebar_position: 4.5
title: 版本与升级策略
---

# 版本与升级策略 {#versioning-and-upgrade-policy}

从 **v1.0.0** 起，DeviceChain 的版本遵循[语义化版本](https://semver.org)。本页说明版本号各部分的含义、承诺涵盖哪些接口、如何从一个发布升级到下一个、功能在移除前会被弃用多久，以及如何公布破坏性变更。

v1.0.0 之前，本页内容均不适用。v1.0.0 之前的发布可能改变什么，参见[1.0 之前的稳定性](./releases-and-upgrades.md#pre-10-stability)。

## 版本号的含义 {#version-numbers}

一次发布就是一个版本标签，`vMAJOR.MINOR.PATCH`。服务镜像、Helm chart、Operator 和 `dcctl` 都以同一版本号发布，因此一次部署只有一个一致的版本号。参见[版本模型](./releases-and-upgrades.md#versioning-model)。

| 部分 | 可以包含 | 不会包含 |
| --- | --- | --- |
| **补丁**（`1.4.1`） | 缺陷修复、安全修复和性能改进。 | 对受保障接口的变更，或任何移除。 |
| **次版本**（`1.5.0`） | 新功能、新字段和新操作、新的可选设置、新的数据库迁移，以及弃用。 | 移除下文受保障的任何内容，或改变现有调用的含义。 |
| **主版本**（`2.0.0`） | 移除和含义变更，包括此前由次版本弃用的内容。 | 除其发布说明和升级章节所述之外，主版本之间不作任何承诺。 |

## 承诺涵盖的范围 {#compatibility-surfaces}

平台各部分的承诺强度并不相同。有些接口是设备、你的代码和脚本所依赖的，只会在主版本中变化。另一些是调优和运维界面，只要发布说明写明，就可以在次版本中变化。

### 受保障：只在主版本中做不兼容变更 {#covered-interfaces}

| 接口 | 涵盖内容 |
| --- | --- |
| **设备协议** | 设备收发的 MQTT 和 HTTP 载荷、主题与 subject 布局，以及凭据类型。适用于 `1.x` 的设备，对之后每个 `1.y` 仍然适用。 |
| **GraphQL API** | 所提供 Schema 中的每个字段、参数、类型和操作。次版本只向 Schema 添加内容；不会移除或重命名任何内容、改变类型、把可选参数改为必填，也不会改变现有字段的返回内容。 |
| **npm 包** | `@devicechain/client`、`@devicechain/dashboards`、`@devicechain/widgets`、`@devicechain/widget-sdk` 和 `@devicechain/brand` 的公开导出。控件 SDK 还有自己的 `sdkApiVersion`，决定已保存的控件是否仍能渲染；参见[控件版本与兼容性](../guides/widget-versions-and-compatibility.md)。 |
| **C# SDK** | NuGet 包 `DeviceChain.Sdk` 的公开 API，Unity 包基于它构建。 |
| **`dcctl`** | 其命令、子命令和标志。次版本不会移除标志，也不会改变标志的含义。 |
| **Instance API（从 v2.0 起）** | `core.devicechain.io/v1 Instance`：spec 和 status 字段、条件类型和原因，以及已记录的注解和终结器。 |

次版本可以添加的内容适用两条规则，请把客户端写成能容忍它们：

- GraphQL 响应中会出现**新字段和新类型**。忽略你不认识的。
- 枚举中可能出现**新值**。把未知值视为“我还不处理的情形”，而不是错误。

以下接口**自 v2.0 起受兼容性保障**：

- **会话内加强验证。** `stepUp(refreshToken, code)` 及其 `AuthToken` 结果。调用者必须使用本人符合条件的密码会话，并已注册身份验证器。
- **命令来源记录。** `Command.originClass`、`CommandBatch.originClass` 及 `OriginClass` 的分类含义。旧记录可返回空值。`EMERGENCY` 和 `SAFETY` 为保留值。控制准入的强制执行仍处于预览阶段。
- **流和对象备份。** `dcctl backup`、`dcctl backup inspect --verify` 和 `dcctl restore --plan`、其选项和结果含义，以及可读取的备份清单格式。验证检查清单所列的字节。规划检查身份和清单覆盖范围，不进行更改。这些操作不会建立协调的恢复检查点。
- **MCP 技能。** 技能名称、`skill://` 资源 URI 和提示名称。技能文本可在任何版本中更改。
- **按需启用和发现自动化区域。** 按需启用入口（`--enable-area automation` 以及通过 `dcctl enable-area` 启用 `automation`）、`automationInfo` 及其专用类型，涵盖各项限制、`compilerBuild` 和 `activationServed` 的含义。`activationServed` 表示运行版本中是否提供激活。意图升级审核和激活仍处于预览阶段。
- **X.509 证书就地续期。** `setProvisioningProfileRenewal`、`X509RenewalPolicyInput`、`x509RenewalEnabled`、`x509RenewalGraceSeconds`、`x509RetireOnFirstUse` 字段和文档所述的 MQTT 续期行为。续期须按需启用，并要求信任锚关闭 OCSP。宽限期仅用于续期。
- **控制台德语支持。** 德语区域设置及持久保存的 `de` 选项。翻译文案可在任何版本中更改。
- **配置文件能力。** `deviceCapabilityDiscovery`、`setDeviceProfileCapabilityBindings`、绑定字段及专用类型、`SETPOINT` 和 `MEASURE` 角色，以及 `DEVICECHAIN_LIGHTING` 词汇包标识符。写入绑定仍要求启用能力编写。
- **MCP 意图读取。** `list_intents`、`get_intent`、`get_intent_versions` 和 `get_intent_shadow_report`，包括各自的参数、结果字段、分页、生命周期筛选、`untrusted` 包装字段和报告时间窗口。它们与 `list_intent_events`、`get_intent_configuration_counts` 和 `list_intent_plans` 一同受保障。仍须启用自动化区域，并具备所需的 OAuth 作用域和租户权限。

### 不受保障：在发布说明中描述 {#best-effort-interfaces}

这些可以在次版本中变化。变化时，发布说明以及该版本在[发布与升级](./releases-and-upgrades.md)中的章节会写明，并说明你需要做什么：

- Helm chart 的值和实例配置文档
- 指标名称和告警名称
- MCP 工具目录（工具名称、输入和结果结构），上文列出的受保障工具除外

### 预览：在有限时间内可能在次版本中变更 {#preview-interfaces}

新增的对外接口可以先在**预览**层级中度过第一个次版本，之后才纳入上述承诺。处于预览层级的接口会在你阅读它的地方说明这一点：
在其参考或指南页面中，对于该接口中的每个 GraphQL 操作、字段、参数、类型和枚举值，则写在各自的描述里。接口处于预览期间，可能在次版本中发生不兼容的变更；发生时，该版本在
[发布与升级](./releases-and-upgrades.md)中的小节会说明变更内容和应对办法。接口在满足自身规定的提升条件后纳入保障。
**默认**条件是进入预览层级后经过两个次版本；接口可以在下文规定不同的条件。每个列出的接口都说明适用的条件。
对预览接口的不兼容变更并不豁免于项目的兼容性检查：它要像其他任何变更一样，在那里声明为有意的破坏性变更，
因此预览变更不会在无人察觉的情况下发布。预览层级的文件格式带有版本号，例如 `v1alpha1`，不认识该版本的工具会拒绝该文件，而不是去猜测。

#### Instance API 兼容性 {#instance-api-compatibility}

**Instance `v1` 从 v2.0 起受兼容性保障。** `v1` 是存储版本。
现有的 status 承诺继续有效：所有 status 字段均可选，只允许添加内容，读取方将未知的条件类型和原因视为 Unknown。
Instance `v1beta1` 自 v2.0 起弃用，并在整个 v2.x 系列中继续提供服务。请在 Instance 清单中使用 `core.devicechain.io/v1`。
v2.0 不会移除 `spec.grafanaSSO`、`spec.compact` 和 `InstanceConfiguration` 类型。
它们在弃用期间仍然可用；移除属于 v3 的工作，且必须满足[弃用](#deprecation)章节规定的两个次版本的弃用期。
自 v1.16 起，`dcctl install` 会以 `v1` 存储 Instance 的新写入；现有 Instance 会在下一次写入时转为 `v1` 存储，两个版本均继续提供服务。

#### 执行器 API 的提升 {#executor-api-promotion}

**`ExecutorEnrollment` 和 `InstanceOperation` 保持 `core.devicechain.io/v1beta1`，并从 v2.1 起受兼容性承诺保障。**
它们是两个次版本预览期限的明确例外：在已发布版本中启用操作执行时开始受保障，前提是
拒绝不安全实例操作的检查已发布并且已具备明确的提供方权限。它们提供的接口从该版本起受兼容性承诺保障；
之后任何 API 版本提升都必须保留现有持久化对象。仅提升 Instance v1 不会提升执行器类型。
从 v2.1 起可以执行升级和功能区域更改（参见[执行已批准的请求](./kubernetes-operator.md#executor-runner)）。
使用它们的命令和提供商控制台从 v2.1 起处于预览阶段。

规则测试和产品即代码**从 v1.10 起受兼容性承诺保障**，从该版本起不再属于预览。
规则测试包括 event-processing API 的 `evaluateRules` 操作、场景文件和测试文件的格式，以及读取它们的 `dcctl test` 命令（参见[测试你的规则](../guides/testing-your-rules.md)）。
产品即代码包括 `dcctl product export`、`plan` 和 `apply` 命令及其包格式（参见[产品即代码](../guides/product-as-code.md)）；这两类接口均在 v1.3 进入预览。

其他预览接口包括代理操作：`act:*` OAuth 作用域及其派生的提议权限；代理策略操作（`agentPolicy`、`agentPolicyVersions`、`saveAgentPolicyDraft`、`publishAgentPolicy`、`rollbackAgentPolicy`、`setAgentActuation`）及其文档（格式 `v1alpha1`）；`agentActuationDecision` 和 `agentExecutionDecision` 查询；运维人员的按租户控制（`tenantAgentActuation`、`setTenantAgentActuationSuspended`）；代理服务账户的创建（`ServiceAccountCreateRequest.agent`）和 `ServiceAccount.roles` 中描述的代理令牌权限；以及代理提议操作（`proposeAlarmAction`、`approveAgentProposal`、`rejectAgentProposal`、`agentProposals`、`agentProposal`）和 command-delivery 的 `proposeCommand`、`approveAgentProposal`、`rejectAgentProposal`、`agentProposals`、`agentProposal`（参见[代理操作](../concepts/mcp.md#agent-actions)）；提升条件：**在后续的某个次版本中，须待审批采用通用审批模型之后**。
启用后，MCP 提供预览提议工具 `propose_alarm_action`、`propose_command`（调用 `proposeCommand`）、`propose_bulk_change`（调用 `proposeBulkChange`）和 `propose_intent`（调用 `proposeIntent`），以及读取提议的 `get_proposal` 和 `list_my_proposals`。
它们将**在后续的某个次版本中提升，须待审批采用通用审批模型之后**。由人在控制台批准；MCP 不提供批准、拒绝或执行工具。普通 MCP 读取工具仍属于上述不受保障的工具目录。

在 **v2.1** 中，MCP [视图](../concepts/mcp.md#views)进入预览层级：`ui://devicechain/telemetry-chart` 资源、`aggregate_measurements` 指向它的链接，以及该工具的 `window`、`units` 和 `unitsUnavailable` 结果字段；还有 `get_device_status` 工具及其 `ui://devicechain/device-status` 资源；以及 `ui://devicechain/proposal-review` 和提议工具的 `submit`、`reviewUrl` 结果字段，以及它们的 `expectedDigest` 参数和 `AgentAlarmProposalInput`、`AgentCommandProposalInput`、`AgentBulkChangeProposalInput`、`AgentIntentProposalInput` 上同名的 GraphQL 输入字段。提升条件：默认的两个次版本规则。

在 **v2.1** 中，收藏夹进入预览层级：user-management 的 `myFavourites` 查询和 `setFavourite` 变更，以及 `Favourite`、`FavouriteTarget` 和 `FavouriteKind`；dashboard-management 的 `DashboardSearchCriteria` 中的 `ids` 和 `PublishedDashboard` 的 `id`；以及控制台的[收藏夹](../user-guide/console-at-a-glance.md#favourites)列表。提升条件：默认的两个次版本规则。

自动化审查：device-management 的 `automationReviewPolicy`、`automationReviewBreakGlass`、`automationReview`、`automationReviews`、`setAutomationReviewPolicy`、`approveAutomationReviewPolicyChange`、`cancelAutomationReviewPolicyChange`、`runAutomationReview`、`approveAutomationReview`、`rejectAutomationReview`，以及 event-processing 的 `compareRuleVersions`（仅限服务身份；参见[自动化变更审查](../concepts/automation-change-review.md)）；提升条件：**在后续的某个次版本中，须待审批采用通用审批模型之后**。

`user-management` 的 `proposeAssistantAlarmAck` 变更操作处于预览阶段，默认关闭。使用 `dryRun: true` 可检查单个告警，不会保存提案。要提交审批，请使用 `dryRun: false`，沿用原来的 `requestId`，并将预览返回的摘要填入 `expectedDigest`。如果收到 `OUTCOME_UNKNOWN` 或响应丢失，请使用相同的参数再次提交，取回回执。

**委派告警确认（Preview）。** user-management 的 `delegatedAlarmAckProposalAuthority` 和 `delegatedAlarmAckReviewAuthority` 查询在未启用时返回 null。在 device-management 中，提案人通过 `previewDelegatedAlarmAck` 和 `submitDelegatedAlarmAck` 预览并提交提案，通过 `delegatedAlarmAckReceipt` 或 `delegatedAlarmAckReceipts` 查看自己的回执。审核人使用 `delegatedAlarmAckForReview`、`approveDelegatedAlarmAck` 和 `rejectDelegatedAlarmAck`。整个流程将**在后续的某个次版本中提升，须待审批采用通用审批模型之后**。

**告警负责人（预览）。** user-management 的 `alarmOwnerSession`、`alarmOwnerCandidates`、`alarmOwnerMembers` 和 `alarmOwnerTarget` 查询默认关闭，可能在次版本中变更。同一预览还包括 device-management 的 `assignment` 字段、`owner` 筛选条件、`alarmAssignmentHistory` 和 `setAlarmOwner`。

**建筑平面图（预览）。** 在 device-management 中：`buildings`、`buildingsByToken`、`publishedBuilding`、`buildingView`、`buildingReportedPositions`、`buildingVersions`、`buildingVersion` 和 `buildingDraft` 查询；`createBuilding`、`saveBuildingDraft`、`refreshBuildingFrame`、`publishBuilding`、`rollbackBuilding`、`deleteBuilding`、`placeDevice` 和 `unplaceDevice` 变更；它们传输的平面图文档（`schemaVersion` 1 至 3）；存储和读取楼层图片的地址；以及控制台的[建筑](../user-guide/buildings.md)页面。提升条件：默认的两个次版本规则。

房间围栏预览包括 `publishedBuilding` 的 `roomFences` 字段、`GeoFence` 的 `roomOwner` 字段、`buildingDraft` 的 `roomRules` 字段、`bindRoomFence`、`retireRoomFence`、`previewBuildingPublication` 和 `publishBuilding` 的可选参数 `roomConfirmations`。

用于仪表板的建筑组件也处于预览阶段：组件 ID `building` 及其选项；`@devicechain/dashboards` 中的 `BuildingRead`、`BuildingRoomView` 和 `BuildingView` 类型，以及 `WidgetDataSource` 和 `DashboardHub` 的 `readBuilding` 方法；还有设置控件 `building-token`。提升条件：默认的两个次版本规则。

两个 npm 入口点处于预览阶段：`@devicechain/widgets/scada` 把读数转换为工艺符号的状态；`@devicechain/widget-sdk/thresholds` 无需 React 即可确定某个值所在的严重级别区间。提升条件：默认的两个次版本规则。这两个软件包的其他[入口点](../reference/npm-packages.md)仍受兼容性承诺保障。

GraphQL 预览接口包括其专用的输入和结果类型、字段、参数及枚举值，提升条件与所属操作相同。`ServiceAccount.agent` 字段不属于预览：从引入它的版本起即受兼容性承诺保护。普通服务账户的角色仍受保障。

批量变更就绪检查从 **v1.9** 起进入预览阶段，预览期限也从该版本开始。
在 **v1.10** 中，设备侧功能称为批量变更：`bulkChangeReadiness` 查询、
`BulkChangeReadiness` 和 `BulkChangeEnforcement` 类型及其字段和枚举值，以及
`dcctl bulk-change readiness` 命令。已弃用的 `fleetOperationReadiness`、
`FleetOperationReadiness`、`FleetOperationEnforcement` 和 `dcctl fleet-op readiness`
仍可使用，以兼容包括 v1.9 在内的客户端。更名不会重新计算预览期限。按默认的两个次版本规则，自 **v1.11** 起受兼容性保障。
它们需要 `fleet:operate` 权限；具有受限范围的成员无法使用。

在 **v1.10** 中，最初的批量变更操作进入预览阶段：查询 `bulkChange`、`bulkChanges`、
`bulkChangeLines`、`planBulkChange`、`previewBulkChangeResume` 和 `previewBulkChangeReversal`，
变更操作 `createBulkChange`、`startBulkChange`、`pauseBulkChange`、`resumeBulkChange`、
`abortBulkChange`、`reverseBulkChange` 和 `resolveAmbiguousBulkChangeLines`，以及它们专用的类型、
输入、枚举值和错误码，还有最初的 `dcctl bulk-change` 命令（不含 `readiness`、`state` 和 `evidence`）。按默认的两个次版本规则，自 **v1.12** 起受兼容性保障。
规划、创建、启动、恢复、撤销和裁定需要 `device:write` 和 `fleet:operate`；暂停和中止需要
`device:write`；读取需要 `device:read`。代理和服务身份以及具有受限范围的成员会被拒绝。某些类型的[批量变更](../guides/bulk-changes.md)需要额外权限，有些操作要求你最近通过了第二因素验证。

在 **v1.11** 中，device-management 的意图观测查询进入预览层级：`configurationKeyStateDigest`、`configurationKeyState`、`groupTargetsIntersect`、`previewIntentBulkChange`、`bulkChangeGranteeStanding` 和 `intentBulkChangeReadiness`，以及它们专用的输入和结果类型与拒绝代码。它们供平台的自动化服务内部使用：每个查询只响应主体为该服务的服务令牌，个人、具有受限范围的成员和代理会被拒绝。按默认的两个次版本规则，自 **v1.13** 起受兼容性保障。

在 **v1.11** 中，设备群目标快照进入预览层级：查询 `fleetTargetSnapshot` 和 `fleetTargetSnapshotMembers`，变更操作 `createFleetTargetSnapshot`，以及它们专用的类型、输入和错误代码（参见[设备群目标快照](../reference/graphql-api.md#fleet-target-snapshots)）。按默认的两个次版本规则，自 **v1.13** 起受兼容性保障。三者都需要 `device:read`；具有受限范围的成员只能使用其访问权限所指定的组，代理和服务身份不能创建快照。

在 **v1.12** 中，设备群状态汇总进入预览层级：查询 `fleetStateSummary` 及其专用的类型、输入和枚举，以及 `dcctl bulk-change state` 命令及其参数和输出（参见[设备群状态汇总](../reference/graphql-api.md#fleet-state-summaries)）。按默认的两个次版本规则，自 **v1.14** 起受兼容性保障。该查询需要 `device:read`；对具有受限范围的成员，只统计它可以读取的设备。

在 **v1.11** 中，自动化区域的 `previewIntent` 查询进入预览层级，以及它的 `IntentPreview` 和 `IntentPreviewDeclaration` 类型与资格代码。它需要同时具备 `intent:write` 和 `device:read`；代理和服务身份以及具有受限范围的成员会被拒绝。按默认的两个次版本规则，自 **v1.13** 起受兼容性保障。

在 **v1.12** 中，自动化区域的 `Intent.status` 字段及其 `intentPlans` 和 `intentShadowReport` 查询进入预览层级，以及它们专用的类型（`IntentStatus`、`IntentPlan`、`IntentState`、`IntentHealth`、`IntentPlanSearchCriteria`、`IntentPlanSearchResults`、`IntentShadowReport`、`IntentShadowStatusTime`、`IntentShadowCodeCount`）、它们提供的状态代码，以及拒绝代码 `INVALID_WINDOW` 和 `WINDOW_TOO_LARGE`。它们需要 `intent:read`；服务令牌和有范围限制的成员会被拒绝。按默认的两个次版本规则，自 **v1.14** 起受兼容性保障。

在 **v1.13** 中，另外三个意图相关接口进入预览层级。意图事件源：自动化区域的 `intentEvents` 查询及其专用类型和游标、MCP 工具 `list_intent_events`，以及带 `--after` 标志的 `dcctl intent status TOKEN --watch`；需要 `intent:read`，范围受限的成员和服务令牌会被拒绝。意图配置计数：`intentConfigurationCounts` 查询及其专用类型、`dcctl intent counts` 及其标志和输出，以及 MCP 工具 `get_intent_configuration_counts`；需要租户范围的 `intent:read` 和 `device:read`。MCP 工具 `list_intent_plans`。按默认的两个次版本规则，自 **v1.15** 起受兼容性保障。

在 **v1.13** 中，发布围栏（rollout fence）的读取侧进入预览层级：`dcctl rollout-fence status` 及其标志（`--instance`、`--kube-context`、`--output`）、带稳定原因码的 JSON 输出，以及它的退出状态（0、1 和 2）。该围栏处于休眠状态：目前没有任何功能读取协议下限，提升下限的命令是隐藏的，不在覆盖范围内。按默认的两个次版本规则，自 **v1.15** 起受兼容性保障。

在 **v1.11** 中，`dcctl doctor` 进入预览层级：该命令、它的标志（`--instance`、`--kube-context`、`--json`、`--expect-fail`、`--timeout`）、它输出的检查标识（`db-secret`、`migration`、`privileges`、`serving-pods`、`config-wiring`、`config-document`、`runtime-load`、`broker-anonymous`）、它们的状态以及退出状态（0、1 和 2）。它不新增平台的任何对外服务接口：它读取集群。按默认的两个次版本规则，自 **v1.13** 起受兼容性保障。


在 **v1.10** 中，`dcctl setup local` 进入预览层级：`dcctl setup` 和 `dcctl setup local` 命令、它们的标志（`--kube-context`、`--cluster`、`--compact`、`--ha`、`--expose-lan`、`--no-splash`）、它们的屏幕以及退出状态（参见[引导式设置](./install-terminal-ui.md#setup-local)）。按默认的两个次版本规则，自 **v1.12** 起受兼容性保障。它所运行的 `dcctl install` 和 `dcctl bootstrap` 仍受覆盖，且不受其影响。

`dcctl intent list`、`dcctl intent get` 和 `dcctl intent versions` 命令及其标志和输出加入 Preview 层级。需要 `intent:read`；范围受限的成员和服务令牌会被拒绝。更改意图的命令 `dcctl intent create`、`edit`、`publish`、`rollback`、`suspend`、`resume`、`retire` 和 `dcctl intent preview` 也连同其标志、输出和意图文件格式（`apiVersion: automation.devicechain.io/v1alpha1`、`kind: Intent`）加入该层级。这些命令需要 `intent:write`，但执行 `suspend` 时也可以用 `alarm:write` 代替。执行 `preview`、`publish` 和 `rollback` 还需要 `device:read`。执行 `edit` 或不带 `--draft-digest` 的 `publish` 还需要 `intent:read`。范围受限的成员、代理和服务令牌会被拒绝。按默认的两个次版本规则，自 **v1.13** 起受兼容性保障。参阅[读取意图](../guides/intents.md)。

在 **v1.11** 中，控制保持加入 Preview 层级：device-management 的 `controlClaim` 和 `controlClaims` 查询，以及 `placeControlHold`、`renewControlHold` 和 `releaseControlHold` 变更，连同它们专用的类型、输入和枚举值，以及它们全部需要的 `control:hold` 权限。只读查询 `controlAdmission` 与它们一同加入，它需要的是 `device:read`：它回答控制准入对某个效果会给出什么结论，仅作为证据。当 `enforced` 为 false 时，保持只做记录，不拒绝任何操作。为 true 时，保持会阻止其范围内的共享配置写入和命令，但由人直接执行的操作除外。只有直接登录的人员可以放置、续期或释放保持；范围受限的成员只能操作其范围内的保持。按默认的两个次版本规则，自 **v1.13** 起受兼容性保障。参阅[控制保持](../guides/control-holds.md)。

在 **v1.14** 中，签名批量变更证据加入预览层级：device-management 的 `bulkChangeEvidenceExport`
查询及其专用类型和代码、证据下载路径和证据文件格式、管理 API 的 `initializeBulkChangeEvidenceIssuer`
和 `bulkChangeEvidenceTrust`，以及 `dcctl bulk-change evidence` 及其子命令、标志和输出。
按默认的两个次版本规则，自 **v1.16** 起受兼容性保障。参见[签名证据](../guides/bulk-changes.md#signed-evidence)。

公开仪表板分享链接于 **v1.14** 推出，两个次版本后自 **v1.16** 起纳入兼容性承诺。覆盖范围包括 dashboard-management 的 `dashboardShareLinks`
查询及其 `createDashboardShareLink`、`revokeDashboardShareLink` 和 `revokeDashboardShareLinks`
变更和专用类型、公开查看器页面 `/dash/share.html`，以及公开端点的 `sharedDashboard`、`sharedLatest`
和 `sharedHistory` 操作。参见
[公开仪表板分享链接](../user-guide/dashboards.md#public-dashboard-share-links)。

在 **v1.16** 中，快照批量变更能力发现加入预览层级：device-management 的
`bulkChangeSnapshotCapabilities` 查询及其 `BulkChangeSnapshotCapabilities` 类型。它将审查契约版本、
驱动协议、支持的变更种类和各项上限与快照启动是否已激活分开报告。需要 `fleet:operate`；
带范围的成员会被拒绝。能力发现在 v1.17 中仍处于预览阶段。按默认的两个次版本规则，它自 **v1.18** 起受兼容性保障。

以下[批量变更](../guides/bulk-changes.md)新增功能处于预览阶段，目前没有晋升日期。现有操作和命令行选项的兼容性保障保持不变。

| 新增功能 | 进入预览的版本 |
| --- | --- |
| 对显式设备列表使用 `facets.set`，包括通过 `dcctl bulk-change` 使用该功能 | v1.16 |
| 对显式设备列表使用 `devices.setEnabled` 和 `groups.membership`，包括对应的 `devicesSetEnabled` 和 `groupsMembership` 输入 | v1.17 |
| 显式启用后，使用 `createBulkChange` 的 `snapshotToken`、`snapshotKeys` 和 `snapshotWaves` 对快照执行 `config.set` | v1.17 |
| `tenantGovernance` 中按租户层级设置的快照限额（`fleetTargetsPerOperation`、`fleetUnpostedLines`、`fleetEvidenceOpenLines`、`fleetRetainedLines` 和 `fleetAttemptsPerSecond`） | v1.17 |

这些新增功能适用默认两个次版本规则的例外。发布说明宣布某项功能结束预览时，该功能开始受兼容性保障。

在 **v1.17** 中，两项管理查询进入预览阶段。ai-inference 的 `tenantInferenceUsage` 统计已接纳的推理请求，outbound-connectors 的 `tenantConnectorUsage` 统计尝试发送的次数。两者都需要 `usage:read` 权限。自 **v2.0** 起受兼容性保障，这是默认的两个次版本之后的第一个版本。

在 **v1.17** 中，舰队管理器加入预览层级：`FleetManager` 类型（`core.devicechain.io/v1alpha1`）、
`devicechain-fleet` chart 及其值，以及 `dcctl fleet-manager install` 和 `dcctl fleet-manager uninstall`
命令及其标志和输出。在本版本中舰队管理器只做观察。自 **v2.0** 起受兼容性保障，这是默认的两个次版本之后的第一个版本。
参见[舰队管理器](./fleet-manager.md)。

**在 v2.0 中仍为预览。** 上述四类审批接口（代理操作及 MCP 提议工具、自动化审查、委派告警确认）以及针对快照的可选 `config.set` 执行，目标为后续的某个次版本：审批在采用通用审批模型之后，快照执行在通过资格验证之后。在此之前两者都不受保障。上表中其余的批量变更类型和层级限制、舰队提供方、意图激活、待处理的控制保持及其强制执行，以及发布围栏的写入，继续保持预览，并在 v2.2 评审是否提升。`dcctl usage export --include-admissions` 也继续保持预览。

## 支持的升级路径 {#upgrade-paths}

- **同一次版本内**（`1.4.0` 到 `1.4.3`）以及**升级到下一个次版本**（`1.4.x` 到 `1.5.0`）是支持的路径。按[滚动升级](./releases-and-upgrades.md#rolling-upgrades)所述，先运行 `dcctl install`，再运行 `dcctl upgrade`。
- **跳过次版本**不是经过测试的路径。要从 `1.4.x` 升级到 `1.7.0`，请先依次升级到 `1.5.x` 和 `1.6.x`。某个发布的升级章节会说明它是否要求先升级到特定发布，就像目前[事件线路格式](./releases-and-upgrades.md#event-wire-format)一节那样。`dcctl upgrade` 会强制执行这一点：如果目标版本比实例工作负载正在运行的版本（从运行中的镜像读取，而不是声明的版本）高出不止一个次版本，它会拒绝升级；跨越主版本时，只允许升级到该主版本的第一个次版本（`x.0`）。`--allow-skipped-minor` 选项可以覆盖此拒绝；该路径不受支持且未经测试，并且该选项绝不会禁用数据库强制执行的任何保护。
- **数据库迁移始终可以升级。** 从 v1.0.0 起，不会为了采用新发布而重建实例。Schema 变更是追加到该功能区迁移链末尾的迁移，绝不修改已有迁移，并且每个迁移在失败后都可以重新运行。v1.0.0 之前，有些发布完全无法升级进入；这一情况随 v1.0.0 结束。
- **升级用真实数据检查。** 每个发布的升级都会这样演练：在较早发布上写入一个实例的数据，升级它，再读回每一行。发布流程会从上一个稳定发布运行这项检查。检查未通过时发布会中止：不会为它发布 GitHub 发布、`dcctl` 二进制文件或 SDK 包。它的容器镜像和 chart 可能已在镜像仓库中，但它们不构成一个发布。
- **不支持降级。** 新发布可能以较早发布无法读取的方式迁移数据库。dcctl 会强制执行这一点：`dcctl upgrade`，以及在现有实例上重新运行的 `dcctl bootstrap`，会拒绝早于实例所声明版本的发布；`dcctl install` 会拒绝使用比上一次安装该集群的 dcctl 更旧的 dcctl 运行。发布标签在任何镜像仓库中都代表同一个发布，因此从镜像拉取的实例同样适用。这两项检查都没有覆盖选项。早于此策略的 dcctl 不包含这些检查，因此请使用当前发布的 dcctl。如果升级出错，请向前升级到修复后的发布，或按[灾难恢复](./disaster-recovery.md)流程从备份恢复。不要用 `helm rollback` 回退。如果任何版本的 Helm 升级卡住，请遵循[待处理 release 的恢复流程](./releases-and-upgrades.md#v1170-before-upgrade)。

运行升级之前，请先阅读目标发布的升级章节。其中列出升级会检查什么、会拒绝什么，以及你必须先做什么。

## 弃用 {#deprecation}

上文受保障的内容在主版本中被移除之前，先由某个次版本将其弃用。

- **弃用期至少持续两个次版本**，之后才会移除，并且移除只发生在主版本中。在 `1.5.0` 中弃用的内容，不会早于 `2.0.0` 移除，也不会在 `1.7.0` 发布之前移除。
- **被弃用的 GraphQL 字段或参数**用 `@deprecated` 指令标记，并给出指明其替代项的原因。该原因可在 Schema、内省和 [GraphQL API 参考](../reference/graphql-api.md)中看到。
- **被弃用的标志、包导出或设置**会在弃用它的发布的发布说明中注明为已弃用，并给出替代项。
- **被弃用的内容**在整个弃用期内继续按原样工作。

安全问题是唯一的例外。无法以兼容方式做出的修复会在准备好后立即发布，并在发布说明的开头给出迁移到替代项的步骤。

## 支持期 {#support-window}

| 发布 | 获得的修复 |
| --- | --- |
| **最新次版本** | 缺陷修复，以及所有严重级别的安全修复 |
| **前一个次版本** | 高危和严重级别的安全修复，持续到下一个次版本发布后 90 天 |
| 更早的发布 | 无。请升级到受支持的发布 |

修复以各受支持次版本的补丁版本发布。请保持在最新次版本的一个次版本之内；升级到下一个次版本是受支持的路径，所以保持最新每次最多只需一步。[安全政策](https://github.com/devicechain-io/devicechain/blob/main/SECURITY.md)中写明了同样的支持期，以及如何报告漏洞和修复的目标时限。

## 如何公布破坏性变更 {#announcing-breaking-changes}

- **发布说明。** 每个发布在 GitHub 发布页面的说明顶部都有手写的要点。弃用、升级前必须执行的步骤或被拒绝的升级，会先在那里写明，然后才是变更列表。
- **升级章节。** 每个发布在[发布与升级](./releases-and-upgrades.md)中都有一节，写明步骤、所做检查以及你必须修改的内容。
- **Schema。** 被弃用的 GraphQL 字段在所提供的 Schema 中标记，因此读取 Schema 的工具会先于人阅读说明发现它。
- **候选发布。** 候选发布（`vX.Y.Z-rc.N`）是可在正式发布前试用升级的构建。它从不移动 `:latest` 镜像标签。

由于变更在发布说明中公布，请阅读你所安装的每个发布的说明，包括补丁发布。
