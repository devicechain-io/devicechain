---
sidebar_position: 1
title: GraphQL API
---

# GraphQL API

DeviceChain 提供 **GraphQL** API 和用于上传、下载制品的 HTTP 路由。
本页列出端点、获取 Schema 的方法、所有变更遵循的约定，以及每个请求受到的限制。

:::note 状态
自 v1.0.0 起，已发布的 Schema 遵循[版本策略](../deployment/versioning-policy.md)：次版本只做新增，并用 `@deprecated` 标记弃用项，删除要等到主版本。发布的 Schema 文件是权威参考。
默认禁用内省，参见[探索 Schema](#exploring-the-schema)。
:::

## 下载 Schema {#download-the-schemas}

你可以在这里下载服务启动时解析的部分 Schema：

| | |
|---|---|
| **参考页面** | [GraphQL Schema 参考](/reference/graphql/)：每个已发布的 Schema 一页，列出所有查询、变更、订阅和类型及其说明 |
| **索引** | [`/schema/index.json`](pathname:///schema/index.json)：列出每个已发布 API 的认证平面、端点和 Schema 文件。其他条目标有 `api: false`，并附有说明。 |
| **Schema** | `/schema/<area>.graphql`；提供管理平面的五个功能区（`user-management`、`ai-inference`、`outbound-connectors`、`event-management` 和 `device-management`）还包含 `-admin` 文件，user-management 还包含 `-settings` 文件 |

请先查看索引，了解每个已发布 API 的认证平面和接受的令牌。
每个发布的 Schema 文件开头也有注释，说明自身的平面、端点和令牌。
认证平面很重要：向租户开发者提供管理员变更接口，会让他们面对永远无法获得授权的调用。

文件以纯文本提供，允许跨域访问，可以直接获取：

```bash
curl -s https://docs.devicechain.io/schema/index.json | jq '.areas[] | {area, endpoint}'
curl -s https://docs.devicechain.io/schema/device-management.graphql
```

## 端点 {#endpoints}

密码登录、MFA 验证、单点登录、接受邀请或调用 `identityMemberships` 时，可以在 user-management 返回的成员关系列表中同时请求 `tenantName` 和 `tenant`。界面显示租户名称，并继续将 `tenant` 作为 ID 传给 `selectTenant`。如果租户未命名、不存在、处于非活动状态，或当前登录会话无法选择它，名称就会返回 null，此时可显示 ID。租户更名后，再次调用 `identityMemberships` 即可读取新名称。

控制台和仪表盘查看器在已认证的 HTTP 请求收到 401 时，会强制刷新一次租户令牌，
并重放一次相同操作。如果服务器拒绝刷新或再次收到 401，则结束该会话。
如果刷新暂时失败（没有响应、5xx 或 429），请求会以该错误失败，会话保持不变，因此服务中断不会让任何人退出登录。
身份令牌无法刷新；收到 401 时会结束身份会话。

外部 `@devicechain/client` 宿主通过 `setUnauthorizedHandler({ refresh, onEnd })` 启用此行为。
在 `refresh` 中，租户平面使用 `session.forceRefresh(token)`，身份平面返回 null。
在 `onEnd(error, token, identity)` 中，只结束仍持有该令牌的会话。
匿名登录和刷新调用不会触发恢复。未设置处理器时，SDK 仍会立即抛出状态为 401 的 `GraphQLRequestError`。

Ingress 将 `/api/<area>/graphql` 路由到各功能区服务，并移除前缀，
让请求到达服务自身的 `/graphql`。因此以下每个端点都是 `https://<your-host>/api/<area>/graphql`：

| 功能区 | 覆盖内容 |
|---|---|
| `user-management` | 认证：`login`、`selectTenant`、`refresh`，以及租户自身的治理视图 |
| `device-management` | 设备、设备类型、配置文件、资产、区域、客户、组、关系、告警、凭据、检测规则编写 |
| `event-management` | 时序事件查询：`events`、`locationEvents`、`measurementEvents`、`alertEvents`、`bucketedMeasurements`，以及 `calculatedEvents`：在设备已存储的上报上预览计算指标的草稿公式 |
| `device-state` | 实时最后已知状态：`latestMeasurements`、`latestLocation`、`deviceStates`；以及把事件源明确声明在线的设备转回推断在线状态的 `demoteAssertedPresence` |
| `command-delivery` | 命令派发：`createCommand`、`cancelCommand`、设备群批次（`createCommandBatch`、`cancelCommandBatch`）、命令历史 |
| `event-processing` | 检测规则验证、回放预览、规则测试（`evaluateRules`，`dcctl test` 依托于它）、规则健康状况 |
| `dashboard-management` | 仪表盘增删改查和版本管理 |
| `outbound-connectors` | 每租户出站连接器增删改查 |
| `notification-management` | 通知渠道和策略 |
| `update-management` | 空中升级：制品目录、设备分配和按组发布。`default` 和 `full` 配置档包含该功能区；使用 `telemetry` 或 `ingest-only` 的部署需要自行启用（见下文） |
| `ai-inference` | 启用服务后，你可以用 `inferRuleCandidate` 根据自然语言描述起草规则，需要 `ai:infer` 权限。服务还提供 `aiInferenceInfo`。只有 `event-processing` 能调用 `inferSolutionCandidate`。要起草解决方案，请调用 `event-processing` 的 `draftSolutionFromText`（预览）。控制台助手（预览）另提供 `askAssistant`、`assistantStatus` 和 `setAssistantEnabled`。 |
| `automation` | 部署该功能区后，`/api/automation/graphql` 提供已声明的意图、影子评估、配置计数和意图事件 |

`device-management` 上的 `deviceCapabilityDiscovery(deviceToken:)` 会从设备当前生效的已发布配置文件版本中读取能力绑定，需要不受范围限制的 `device:read`。启用能力编写后，`setDeviceProfileCapabilityBindings` 会基于当前修订版替换草稿绑定，需要不受范围限制的 `device:write`。

`user-management` 的 `proposeAssistantAlarmAck` 变更操作处于预览阶段，默认关闭。使用 `dryRun: true` 可检查单个告警，不会保存提案。要提交审批，请使用 `dryRun: false`，沿用原来的 `requestId`，并将预览返回的摘要填入 `expectedDigest`。如果收到 `OUTCOME_UNKNOWN` 或响应丢失，请使用相同的参数再次提交，取回回执。

`device-management` 的**委派告警确认（Preview）**允许你为单个客户提议确认告警。先调用 `previewDelegatedAlarmAck`，再将相同的输入、返回的摘要和唯一的请求 ID 传给 `submitDelegatedAlarmAck`。使用 `delegatedAlarmAckReceipt` 或 `delegatedAlarmAckReceipts` 查看自己的回执。另一人通过 `delegatedAlarmAckForReview` 审核后，调用 `approveDelegatedAlarmAck` 或 `rejectDelegatedAlarmAck`。只有批准后才会确认告警。

**告警负责人（预览）。** 需要有权访问整个租户且具备 `alarm:read` 权限的个人会话。在 `user-management` 中，`alarmOwnerSession` 返回你的成员身份和权限。具备 `member:read` 权限后，可用 `alarmOwnerCandidates` 浏览候选人，用 `alarmOwnerMembers` 按输入顺序解析成员引用。即使页面为空，也要检查 `hasMore`。同时具备上述权限和 `alarm:write` 时，可用 `alarmOwnerTarget` 复核所选成员。查询失败时，成员资格未知。同一预览还包括 device-management 的 `assignment` 字段、`owner` 筛选条件、`alarmAssignmentHistory` 和 `setAlarmOwner`。

要启用建筑预览，请通过 `dcctl` 的 `--values` 传入 chart 值 `buildingsPreview.enabled: true` 和 `fleetSnapshotScalePreview.enabled: true`。
`buildingView` 需要 `device:read` 权限，仅返回你可见的房间和设备。房间轮廓使用各房间内的局部坐标，单位为米。如果你无权读取安装位置，每个设备的位置均为 null，`positionWithheld` 为 true。
`buildingReportedPositions` 最多接受 100 个设备令牌，会略过你无权查看的设备。除 `device:read` 外，还需要 `location:read`。
如果未启用预览或你看不到任何房间，两个查询都返回 `null`。
只有当 `status` 为 `PLACED` 时，结果才会给出最近上报位置所在的房间和坐标。判断楼层需要上报 `elevation`，并且其 `verticalAccuracy` 误差范围完全落在该楼层内。否则楼层保持未知。每个位置都带有查找时所用平面图的 `version`。只应将其绘制在版本相同的平面图上：即 `buildingView` 的版本，或拥有整个租户读取权限的用户所见的 `publishedVersion`。

本地坐标系移动后，使用建筑令牌和草稿时间戳调用 `refreshBuildingFrame`，只更新草稿中的坐标系。发布前请重新检查变更的围栏。

启用房间围栏预览后，拥有整个租户读取权限的用户可通过 `publishedBuilding` 的 `roomFences` 列出围栏。使用 `bindRoomFence` 获取报警规则所需的稳定令牌，移除引用后可用 `retireRoomFence` 停用围栏。两项操作均需与创建三维区域相同的确认。发布形状变更前，请检查 `previewBuildingPublication` 的结果，并按返回顺序将确认信息作为 `roomConfirmations` 传给 `publishBuilding`。

拥有整个租户建筑读取权限的用户可通过 `GeoFence` 的 `roomOwner` 字段查看所属建筑及已发布的房间和楼层。关闭房间围栏或三维区域创建功能后，仍可列出现有绑定。作者可预览变更并解除绑定。解除绑定需要近期的双因素验证，在关闭带有机械设备的平面图时也可进行。`buildingDraft` 的 `roomRules` 说明现在能否绑定其他房间。

另有六个端点使用**独立的身份令牌平面**。请查看每项操作所需的权限。车队管理器可以用服务令牌执行下文所述的那一项查询。

| 端点 | 覆盖内容 |
|---|---|
| `/api/user-management/admin/graphql` | 实例管理 API：身份目录、成员关系、角色目录、租户注册表和等级 |
| `/api/user-management/settings/graphql` | 实例设置 |
| `/api/ai-inference/admin/graphql` | 运维人员注册的推理提供商和每日接纳的推理请求数（`tenantInferenceUsage`） |
| `/api/outbound-connectors/admin/graphql` | 连接器每日尝试发送的次数（`tenantConnectorUsage`） |
| `/api/event-management/admin/graphql` | 每个租户的事件用量（`tenantEventUsage`），只读 |
| `/api/device-management/admin/graphql` | 初始化批量变更证据签发者并发布其公开信任文档 |

这三项用量查询都需要 `usage:read` 权限。传入 `tenant`、`from` 和 `to`，最多查询 366 个 UTC 日，包含起止日期（`YYYY-MM-DD`）。在推理和出站连接器用量查询中，每个 `count` 都是按回执日期统计的整数下限（`quality` 为 `LOWER_BOUND`）。计数为零也可能是因为回执缺失。

每个 `tenantEventUsage` 请求都从同一个数据库快照读取每日总量和 `complete`。`complete=true` 表示 24 个小时汇总均已定稿；在其所属小时定稿之后才存储的事件不计入。

车队管理器的服务令牌可以在 `/api/user-management/admin/graphql` 上调用一个操作：`identitySessionStanding`（预览）。它接受 1 到 10 个 `principal` 与 `sid` 对，为每对返回 `qualifies`，对符合条件的登录还返回身份的 `incarnation`。登录仅在仍处于打开状态且属于当前已启用的身份时才符合条件；空的或格式错误的 `sid` 不符合。超级用户、身份令牌及其他任何调用方都会被拒绝，车队管理器的令牌在管理端点上仅限于这一个查询。

数据平面服务使用**基于能力的授权**：每个解析器检查调用者租户令牌携带的特定权限，例如 `device:write`。
部分权限可能与直觉不同：

- 读取设备凭据需要 `device:write`，不是 `device:read`。
- `latestLocation` 和 `latestLocations` 需要 `location:read`。`device-state` 的其他查询大多需要 `state:read`。`fleetLatestMeasurement` 同时需要 `state:read` 和 `device:read`。
- 由检测地理围栏包含关系的规则触发的告警，只有同时拥有 `location:read` 的调用方才能读取：其触发和清除时间就是设备进入和离开围栏的时间。
  没有该权限时，告警查询、告警计数、`alarmDispositions` 和 `alarmStream` 都会略去该告警，`acknowledgeAlarm`、`clearAlarm`
  和 `setAlarmDisposition` 的响应与未知令牌相同。同一规则的检测结果也按相同条件从 `detectionStream` 中略去，
  `ruleHealth` 则略去其触发时间和次数，并在 `message` 中说明。
- 固定资产的安装位置（`Device.installedPosition`、`Asset.installedPosition`）需要 `location:installed:read`，
  而 `location:read` 包含该权限。这是安装数据，绝不会回退到设备上报的位置。
  调用者若两项权限都没有，读取任何设备和资产时都会得到 `positionWithheld: true`，无论它是否有位置；
  该标志仅针对安装位置。设置和清除安装位置（`setInstalledPosition`、`clearInstalledPosition`）需要
  `device:write`，且仅能访问租户部分数据的成员不能写入安装位置。
- `demoteAssertedPresence` 需要 `state:demote`，不同于前两者。
  默认没有角色直接声明它；只有持有 `*` 超级权限的角色，例如预置的 `tenant-admin`，无需明确授权就能使用。
  它是事件流水线之外唯一写入实时状态投影的接口，一次调用会影响整个事件源的设备。

`sparkplug-ingest` 和 `lwm2m-ingest` 完全不提供 GraphQL，且有意不进入 `/api` 路由。
`event-sources` 虽有路由，但只返回占位 Schema；设备通过传输协议接入它，而不是通过该 API。
`update-management` 同样有路由：其 API 是制品目录（`createArtifact`、`artifact`、`artifacts`、`retireArtifact`），以及将可用制品分配给设备（`assignArtifact`、`cancelUpdate`、`updateAssignment`、`updateAssignments`），或以有上限的发布方式分配给设备组（`createUpdateRollout`、`startUpdateRollout`、`pauseUpdateRollout`、`resumeUpdateRollout`、`abortUpdateRollout`、`updateRollout`、`updateRollouts`、`updateRolloutTargets`）。每个分配带有一次更新尝试，其状态从 `QUEUED` 经 `INITIATED`、`DOWNLOADING`、`DOWNLOADED`、`VERIFIED`、`UPDATING`、`REBOOTING` 到 `UPDATED`，或进入 `FAILED`、`TIMED_OUT`、`UNKNOWN`、`CANCELLED`；只有当设备报告目标版本正在运行（更新需要重启时还须是新的一次启动）时才会到达 `UPDATED`。分配一个尚无处于活动状态的签名者为其签名的制品会被拒绝，除非实例设置了 `updates.allowUnverifiedArtifacts`，该值会显示在 `updateManagementInfo` 中。签名者是公钥，用 `registerArtifactSigner` 注册、用 `revokeArtifactSigner` 吊销（均需要 `artifact:trust`）；`addArtifactSignature` 附加一个会对照制品摘要校验的签名。停在 `UNKNOWN`（设备在安装或重启期间不再出声）的更新会阻止该组件的新分配，直到设备报告它正在运行什么；如果它永远不会报告，可用 `abandonUnknownUpdate(assignmentToken, reason)` 将该更新以 `CANCELLED` 结束，并记录你填写的原因、以你的名义写入审计日志，同时通知设备。它不会查明设备实际运行什么，设备可能处于任一版本，因此在依赖任何一方之前请先查看设备的清单。[空中（OTA）更新](../concepts/over-the-air-updates.md)介绍了其生命周期和设置。制品内容本身不通过 GraphQL 传输，而是使用 `PUT /api/update-management/updates/artifacts/{token}/content` 上传，需携带具有 `artifact:write` 权限的租户访问令牌。Gateway 对这条路由不设正文上限也不缓冲：Traefik 以流方式传递正文，由服务执行它自己的上限，因此在读取镜像之前就会校验令牌。如果你通过自己的控制器路由 API，请确保它不会在服务看到请求之前把请求体缓冲到磁盘，并且其请求体上限不小于你最大的制品。

设备通过 `GET /api/update-management/updates/download/{artifact}?cap=...` 获取已分配的制品。该请求不携带任何租户凭据：`cap` 是平台通过设备已认证的 MQTT 会话发给它的一项授权，只针对某个分配下的一个设备、一个制品，并在十五分钟内过期。需要更多时间的设备可再次请求，得到同一制品的新授权。由于 `cap` 位于查询字符串中，它不能进入访问日志。Traefik 的访问日志默认关闭；如果你打开它，或在前面放了其他代理，请确保 `/api/update-management/updates/download/` 的查询字符串不会写入其中。该端点对 `Range` 请求返回 `206`，因此中断的下载可从中断处继续；在读取制品的任何内容之前，它就会拒绝伪造、已过期或已不再有效的授权。设备被发往的公开 URL 是 `updates.downloadBaseUrl`。除非你设置它，否则 Chart 会根据实例的 Ingress 主机将其推导为 `<来源>/api/update-management`；没有 Ingress 且未设置值的实例没有基址，此时任何设备都无法获得授权。`updateManagementInfo.downloadsConfigured` 表示是否已设置基址。将该值设为空字符串会关闭下载。

### 通过 WebSocket 订阅 {#subscriptions-over-websocket}

提供 GraphQL 订阅的服务也在其 GraphQL 端点接受 WebSocket。
客户端必须协商 `graphql-transport-ws` 子协议，并在 `connection_init` 载荷中发送访问令牌，
格式为 `{"Authorization": "Bearer <token>"}` 或 `{"token": "<token>"}`。
令牌在连接打开时检查一次。

- **WebSocket 只运行订阅。**通过它发送查询或变更会被拒绝，返回错误
  `only subscription operations are accepted over a WebSocket; send queries and mutations over HTTP`，
  不执行任何操作。查询和变更应通过 HTTP 请求发送。
- **访问令牌过期时，连接以代码 `4401` 关闭。**要继续接收数据，需要用新令牌建立新连接并重新订阅。
  `@devicechain/client` 会自动这样重试一次：已建立的连接因 `4401` 关闭后，
  它重新解析令牌、重连、重新订阅，并通过 `connected(true)` 向接收端报告重连。
  .NET SDK 会让 `SubscribeAsync` 抛出包含关闭代码的异常；需要重新订阅才能继续。
- **打开的订阅按连接和按租户设有上限。**一个连接同时最多承载 1,000 个订阅。
  在租户等级中设置 `subscriptionsPerTenant` 即可限制租户的订阅数。若省略该值或值不为正，则使用实例上限（默认为 20,000）。统计范围包括该租户的所有连接、所有提供订阅的服务以及每个服务的所有副本。
  所有 pod 都升级到 v1.11 或更高版本后，仅使用 chart 的安装可以在 Helm values 中设置
  `instance.config.infrastructure.graphql.maxSubscriptionsPerTenant`，或在其外部管理的实例配置文档中设置
  `infrastructure.graphql.maxSubscriptionsPerTenant`。`dcctl --values` 会拒绝该键。
  实例上限缺失、为零或为负时使用默认值 20,000。任何值都不能关闭该上限。
  超出任一上限的 `subscribe` 会收到针对该操作的 `error` 消息，其 `extensions.code` 为 `LIMIT_EXCEEDED`，
  消息中指明是哪个上限（`subscriptions per connection` 或 `subscriptions per tenant`）。
  不会启动任何数据流，连接及其上的其他订阅继续工作。
  数据流结束、客户端完成该订阅或其连接关闭时，名额即被归还。
  副本未关闭订阅就停止运行时，它持有的订阅会在约 35 秒内停止计数。
  每个服务在 `devicechain_graphql_subscription_admissions_total` 指标中统计其决定，
  标签为 `result="admitted"`、`"refused"` 或 `"admitted_unshared"`。
  最后一种表示在无法访问副本之间共享的计数时接受的订阅：在恢复访问之前，每个副本把租户上限应用于它自己持有的订阅。
- **没有订阅的服务拒绝协议升级**，返回 HTTP 400（`this service offers no GraphQL subscriptions`）。

服务器无法解析的订阅会得到语法错误，文档指定了其中不存在的操作时也会得到对应错误。
两者只影响该操作，连接保持打开。

## 查询事件 {#querying-events}

event-management 提供持久事件历史的读取查询。
每个查询接受搜索条件，包括设备、事件类型、发生时间范围、关系锚点（`{type, token}`）和分页，并返回分页结果：

```graphql
query {
  measurementEvents(criteria: {
    pageNumber: 1, pageSize: 50,
    deviceToken: "sensor-001",
    startTime: "2026-06-01T00:00:00Z",
    endTime: "2026-06-24T00:00:00Z",
    anchor: { type: "customer", token: "acme-corp" }
  }) {
    results { deviceToken occurredTime name value }
    pagination { totalRecords }
  }
}
```

`EventSearchCriteria.includeTotal` 为可选字段：省略或设为 true 时，保留精确的 `totalRecords` 计数。大型历史记录可设为 false 以跳过计数，此时 `totalRecords` 为 null。五个事件列表查询（`events`、`locationEvents`、`measurementEvents`、`alertEvents`、`stateChangeEvents`）均返回 `SearchResultsPagination.hasMore`；请求此字段即可判断是否应读取下一页。默认设置下，它等于 `pageEnd < totalRecords`。不计算总数时，`pageStart` 和 `pageEnd` 描述返回的行；空页面的 `pageEnd = pageStart - 1`，且 `hasMore: false`。请等所有 event-management Pod 均运行 v1.7 后再发送 `includeTotal` 或选择 `hasMore`；较早版本的 Pod 会拒绝两者。

- 所有实体都以 token 命名，包括锚点内部。
- 两个时间边界都包含端点，按 `occurredTime` 筛选：即设备报告的时刻，而非平台存储的时刻。
- 结果按从新到旧排列。
- 页码从 1 开始。

所有事件查询都**自动限定于租户**：结果仅包含调用者的租户，没有解析到租户的查询会被拒绝。

事件的 `processedTime` 是平台**收到**它的时刻。
使用平台代理的 MQTT 时，这是代理存储消息的时刻；event-sources 中断后，这可能远早于事件被处理的时间。
其他传输中，它是接入服务收取事件的时刻。

**`measurementEvents` 不按测量名称过滤。**其条件没有 `name` 字段，
所以无法直接表达“该设备的温度读数”。可以在客户端按 `results[].name` 过滤，
或使用接受 `name`、返回时间桶的 `bucketedMeasurements`：

```graphql
query {
  bucketedMeasurements(criteria: {
    deviceToken: "sensor-001",
    name: "temperature",
    startTime: "2026-06-01T00:00:00Z",
    endTime: "2026-06-24T00:00:00Z",
    intervalSeconds: 300
  }) { bucketStart name avg min max sum count }
}
```

:::caution `bucketedMeasurements` 可能暂时缺少回填的旧读数
**现在写入，但按设备控制的 `occurredTime` 计算，读数时间距写入时已超过 30 天**的读数，
可能会立即出现在 `measurementEvents` 中。如果 `bucketedMeasurements` 使用汇总，可能要等到下一次清扫成功后才能看到这条读数，通常在一小时左右。
设备缓存了一个多月的数据或时钟偏差超过一个月时，可能会遇到这种情况。
参见[回填读数和汇总](#backfilled-readings-and-the-rollup)。
:::

### 回填读数和汇总 {#backfilled-readings-and-the-rollup}

如果 `intervalSeconds` 是 60 的正整数倍，且你未设置锚点过滤条件，`bucketedMeasurements` 可以使用汇总。以下情况会使用原始读数：

- 你只能访问租户的部分数据。
- 设备被删除后，其令牌又被重新使用。
- 实例已禁用汇总读取。

汇总每分钟会更新**最近 30 天的窗口**。更早的数据在数据库创建时物化过一次，此后由每小时运行一次（重启后几分钟内也会运行）的清扫再次刷新：每次处理一个数据块的历史，范围从平台保留（或接受）的最早读数到该窗口。

时间戳距今超过 30 天的读数可能先出现在 `measurementEvents` 中。使用汇总的 `bucketedMeasurements` 通常会在下一次清扫成功后显示该读数，一般要等一小时左右。有三种情况会推迟：正在进行的计算指标回填会占用汇总，清扫每五分钟重试一次直到其空闲；事件存储连接池没有空闲连接的实例根本不运行清扫（服务在启动时会记录这一点），连接池扩大后，汇总才能显示这些读数；持续刷新失败的数据块会被跳过，并在逐渐加长的等待后重试，`devicechain_eventmanagement_calc_backfill_rollup_tail_windows_skipped_total{reason}` 会统计这些情况。最近 30 天内的读数可能要等到下一次刷新成功后才会出现在汇总中。如果读数的时间戳比接收时间早了超过 366 天，平台会拒绝该读数。
间隔不是 60 秒整数倍的查询和按锚点过滤的查询都使用原始读数，不受影响。

## 探索 Schema {#exploring-the-schema}

**默认禁用内省。**未额外设置的生产部署不暴露内省接口。
如果 GraphQL 客户端指向端点并期待自动发现文档，内省查询会被拒绝。

因此有两种方式读取 Schema。

**已发布的 Schema 文件**，见[下载 Schema](#download-the-schemas)。
这是可靠方式：无需运行中的实例，也无需令牌，尤其适合仍在评估 DeviceChain 的阶段。
每次文档构建都会根据各服务的 Schema 源文件生成，因此不会与服务解析的 Schema 偏离。
也可以读取仓库中提交的源文件。每个端点对应一个 `.graphql` 文件：
租户 API 使用 `schema.graphql`；同时提供身份令牌 API 的功能区还包含 `admin_schema.graphql` 和 `settings_schema.graphql`。

**开发实例上的内省。**在服务上设置 `DC_GRAPHQL_DEV_TOOLS=true` 以启用。
仅应在开发实例这样设置；默认关闭是有意的。
任何无法解析为布尔值的值都会被视为禁用，不作猜测。启用后可以使用通常的查询：

```graphql
query {
  __schema {
    types { name kind }
  }
}
```

启用开发工具还会在每个服务的 `/graphiql` 提供 **GraphiQL 浏览器**。
通过 Ingress 访问时是 `/api/<area>/graphiql`；直接端口转发到 Pod 时是 `/graphiql`。
浏览器向自身访问路径对应的端点提交请求，因此 Ingress、端口转发和控制台开发代理三种路由都可用。
在 `v0.12.0` 之前，页面能够加载，但所有查询都会失败，因为它指向没有任何服务提供的路径。

## 约定 {#conventions}

- 除内部 ID 外，还通过人类可读的 **token** 定位实体。
- 列表查询接受带分页的搜索条件输入。
- 变更遵循 `create* / update* / delete*` 命名方式。

### 更新写入记录的哪些部分 {#an-update-replaces-the-whole-record}

**每个 `update*` 变更都是部分更新，而且只有一个约定。**
它们使用专用的 `*UpdateRequest`，绝不使用对应 `create*` 的输入，并区分三种状态，而非两种：

| 字段发送内容 | 存储值的变化 |
| --- | --- |
| 不发送，字段缺失 | 保持原样 |
| 明确的 `null` | 清除 |
| 一个值 | 设置为该值 |

个别**字段**仍可能不同：不允许清除的必需引用、只写密钥、根本不在更新输入中的字段。
这些在[默认规则不适用的情况](#where-the-default-does-not-hold)中列出。
自动化任何操作前请先阅读。

改名只是改名：

```graphql
# Changes the name. The description, the externalId, the metadata and the device's
# type are all left exactly as they were, because none of them is mentioned.
mutation {
  updateDevice(token: "sensor-001", request: { name: "Cold store probe" }) {
    token
    name
  }
}
```

**只发送打算修改的内容。**完整替换 API 容易让人形成读取记录、再把整个记录提交回去的习惯，
但这里不应这样做。它增加工作量，也扩大覆盖并发编辑的窗口；对只写 `secret` 字段而言，
甚至会造成破坏，参见[下方警告](#where-the-default-does-not-hold)。

部分更新缩小了并发冲突，但没有消除冲突。
修改不同字段的两个写入者不再相互覆盖，修改同一字段仍会覆盖。
`updateDashboard`、`updateConnector`、`updateAiProvider`、`updateNotificationPolicy`、`updateArea`、
`updateAsset`、`updateCustomer` 和 `updateEntityGroup`
接受可选的 `expectedUpdatedAt`；存储时间戳在读取后发生变化时会拒绝写入。
传入最近读取的 `updatedAt`，或省略以采用最后写入者获胜的语义。
不要直接发送 `create*` 响应中的 `updatedAt`：先重新读取记录，否则即使没有其他修改，第一次受保护更新也可能被判定过时。

#### 更新时如何指定记录 {#the-token-argument-names-the-record}

大多数 `update*` 变更都用**参数** `token: String!` 指定记录。
`updateRole` 还接受 `scope: String!`，由 scope 与 token 共同定位角色。
`updateOauthClient` 使用 `clientId: String!`，`updateDashboardNote` 使用 `id: ID!`。
`updateProfile` 修改当前登录身份，无需指定记录。

载荷不携带 token。每个[部分更新](#which-mutations-are-partial-updates)输入都没有 `token` 字段，
因此载荷 token 与参数不一致的情况无法表达：Schema 会拒绝它。

以前有两种其他行为，现在都已消失：

- 载荷 token 必须与参数一致；不一致时拒绝，空值视为“未指定”。最后两个采用这种行为的变更也已转换。
- 载荷 token 表示记录的新 token，过去用于重命名配置文件、连接器、提供商和通知渠道。
  现在四者都有[独立的重命名变更](#renaming-a-record)，平台最后一个携带 token 的更新输入也随之消失。

载荷中的 token 不能再**清空**记录，也不能让变更写入其他记录。

#### 重命名记录 {#renaming-a-record}

四种记录过去通过在完整替换更新载荷中发送不同 token 来重命名。
现在各自有专用变更，新 token 只可能有一种含义：

```graphql
renameDeviceProfile(token: String!, newToken: String!): DeviceProfile!
renameConnector(token: String!, newToken: String!): Connector!
renameAiProvider(token: String!, newToken: String!): AiProvider!
renameNotificationChannel(token: String!, newToken: String!): NotificationChannel!
```

四者遵循同一约定：

- 空白 `newToken`（空字符串或只有空白）会被拒绝，避免存在无法定位的记录。
- 重命名为当前已有 token 是幂等成功，返回该记录，因此部分失败后的重试安全。
- 同类其他记录已占用的 token 会被明确拒绝，`extensions.code` 为 `CONFLICT`，
  无论冲突来自查询，还是抢先完成的并发重命名。参见[必须唯一的值](#unique-values)。
- 所需权限与对应更新相同：重命名是编辑记录，不是新的操作类型。

这些记录一直设计为可以重命名，因为依赖者通过内部 ID 而非 token 引用它们。
包括渠道的投递密钥和策略规则保存的渠道 ID、连接器凭据、提供商 API 密钥及其等级授权和各租户模型分配。
重命名不会使这些引用成为孤儿。

重命名仍会影响两项内容，请事先检查：

- 规则动作通过 token 指定连接器，因此指向已重命名连接器的规则必须更新引用。
- `renameDeviceProfile` 在配置文件已发布或被设备类型采用后会直接拒绝重命名，
  因为从此发布规则和设备名册都通过 token 指定它。

`updateNotificationPolicy` 不需要重命名变更：没有对象按策略 token 引用它，
所以通过创建新策略并删除旧策略来迁移。

**地理围栏的 token 不可变。**`updateGeoFence` 过去协调两个 token 并拒绝不一致。
现在输入不携带 token，所以没有请求能要求重命名。
原因不变：检测规则在已编译表达式中通过 token 指定围栏，而本服务无法重写这些表达式，
重命名会让所有规则引用不存在的围栏，却返回成功。
需要不同 token 的围栏时，**先创建新的，再删除旧的**。
反过来做，可能失去已保留的顶点容量，导致无法重新创建围栏。

:::note[此行为已改变]
本版本之前，更新中的 token 处理既不统一，也不安全，两类失败都返回成功。
参见[token 处理如何改变](#how-token-handling-changed)。
:::

##### token 处理如何改变 {#how-token-handling-changed}

过去大多数 `update*` 变更按载荷 token 定位记录，完全忽略参数。
如果 `token:` 指定一个实体，`request.token` 指定另一个，会无声更新后者并返回它。
其余变更虽然遵循参数，但会把载荷 token 写入存储值，因此载荷仍然移动了记录。
空载荷 token 会清空记录的 token，让仍存在的行无法被定位；`token: String!` 允许这种值，因为 `""` 是有效的非空 String。

依赖载荷指定记录的客户端，现在会收到错误，而不是写错行。
在更新中发送 `token: ""` 的客户端，现在也会收到错误，而不是破坏记录身份：
重命名变更会拒绝它；部分更新则由 Schema 拒绝，因为输入没有可发送 `token` 的字段。
还有一组变更过去会*忽略*空 token，即“必须一致”规则，它们也已全部转换。

### 默认规则不适用的情况 {#where-the-default-does-not-hold}

以下是本版本 API 的字段级例外。最后两行描述字段类别并举例，不逐项穷举。
[发布的 Schema](#download-the-schemas) 中每个字段的注释都会说明是否可清除。
不是例外的字段遵循前述三种状态：缺失则保持，`null` 清除，值则设置。

| 字段 | 省略后的行为 |
| --- | --- |
| `updateNotificationChannel`、`updateConnector`、`updateAiProvider` 的 `secret` | **保留。**发送值会轮换；`null` 或空字符串会删除。密钥无法读回，因此省略就是“保持凭据”。webhook 配置声明 `bearer` 或 `header` 认证的通知渠道不允许没有密钥 |
| `updateTenantTier` 的 `config` | **保留。**清除等级设置会改变该等级所有租户的配额，省略不能清除；发送 `null` 或 `{}` 才会清除 |
| `updateEntityGroup` 的 `selector` | 省略则**保留**。与大多数部分更新字段不同，它不能*清除*：拒绝 `null`，因为无选择器的动态组不匹配任何实体且无法修复。静态组完全拒绝选择器 |
| `updateDashboard` 的 `definition` | 省略则**保留**，允许只改名而不重发文档。与上述 `selector` 一样，不能*清除*：拒绝 `null`，因为没有定义的仪表盘无效。无效定义会拒绝整个更新，所以同时发送的改名也不应用 |
| `updateProvisioningProfile` 的 `credentialType` | **不在更新输入中。**目前自动注册只能签发一种凭据类型，因此该字段只能重复已存储值。以前省略它的任何更新都会把它*重置*为 `ACCESS_TOKEN` |
| 设备配置文件或实体组的 `activeVersion` | 无影响：这里完全不可写，只能通过发布和回滚改变 |
| `updateEntityGroup` 的 `memberType` / `membershipMode` | **不在更新输入中。**两者均属于身份，不能表达修改，而非提交后拒绝 |
| `updateTenant` 上的租户[治理覆盖值](../concepts/governance.md) | **保留。**发送 `null` 会移除覆盖，表示**先继承等级，再继承平台默认值**，绝非零，也不是“无限制” |
| 记录存在所必需的字段，例如 `updateConnector` 的 `type` 和 `config`；`updateAiProvider` 的 `kind`、`model`、`enabled`；`updateNotificationChannel` 的 `channelType` 和 `enabled`；`updateNotificationPolicy` 的 `enabled`；`updateTenant` 的 `tierToken`；`updateOauthClient` 的 `redirectUris` 和 `scopes`；以及[值得了解的字段](#two-fields-on-converted-mutations)中列出的必需引用和字段 | 省略则**保留**。明确的 `null` 会被拒绝，不会清除 |
| 与另一字段一起验证的字段，例如 `updateAiProvider` 的 `endpoint`，以及 `updateDetectionRule` 的 `entityGroupToken` / `entityGroupVersion` | 省略则**保留**。只有与另一字段值组合后仍有效时，`null` 才能清除：没有默认地址的提供商类型拒绝 `endpoint: null`；只清除规则组范围的一半而不清除另一半也会被拒绝 |

:::danger 空字符串不表示“保持原样”
对每个只写 `secret` 字段，**`""` 会删除存储的凭据**，变更返回成功。
唯一例外是 webhook 配置声明 `bearer` 或 `header` 认证的通知渠道，此时拒绝整个更新。
填入所有字段的客户端会删除本来不想修改的凭据，失去凭据的连接器每次出站派发都会认证失败。
**省略该字段。**参见[密钥和空字符串](#secrets-and-empty-strings)。
:::

#### 密钥和空字符串 {#secrets-and-empty-strings}

密钥无法读回，因此没有内容可以重发；API 的规则是省略即保留。
“读取记录、改一处、全部提交回去”是完整替换 API 培养的习惯，针对那种 API 编写的客户端仍会这样做。
填满所有字段意味着给原本不想修改的凭据发送 `secret: ""`，从而删除它。

`null` 同样删除凭据。这是平台对 null 的一般含义，不是例外：null 清除指定字段。
这些字段过去采用相反的规则，null 保留、只有 `""` 删除；现在已不再如此。

#### 文本去除首尾空格，凭据不处理 {#text-and-credentials}

名称、描述以及类似的显示文本，例如名字、姓氏、图标、单位、等级颜色，存储时都会去除首尾空格。
空值或纯空白值会清除它，读回为 `null`。创建和更新都如此，
因此重新发送读取到的值对遵循此规则的内容不是修改。
旧版本保存的带首尾空格的值，例如人名，会在更新第一次指定该字段时去除空格。
`metadata`、渠道 `config`、仪表盘 `definition` 等结构化文本不作这种处理。

对于 `MQTT_BASIC`，请在 `credentialValue` 中发送密码。新密码的长度必须在 **16 到 4096 字节**之间（含上下限）。
首尾空格也计入长度。服务器按你发送的原始字节计算带密钥的摘要，只存储该摘要。以前设置的较短密码在你更改之前仍然有效。

将凭据类型改为 `MQTT_BASIC` 时，必须在同一请求中提供密码。更新已有的 `MQTT_BASIC` 凭据时，省略 `credentialValue` 会保留密码，传入空字符串或显式 `null` 会清除密码。没有密码时，该凭据无法通过认证。

### 哪些变更是部分更新 {#which-mutations-are-partial-updates}

**全部都是。**转换按功能区逐步完成，现在已全部完成。
本节记录各功能区的变化，供针对旧行为编写客户端的人了解。

**device-management。**每个 `update*` 使用专用 `*UpdateRequest`：

`updateDeviceType` · `updateDevice` · `updateAssetType` · `updateAsset` · `updateCustomerType` ·
`updateCustomer` · `updateAreaType` · `updateArea` · `updateMetricDefinition` ·
`updateCommandDefinition` · `updateDetectionRule` · `updateGeoFence` · `updateEntityGroup` ·
`updateDeviceCredential` · `updateProvisioningProfile` · `updateEntityRelationshipType` ·
`updateDeviceProfile` · `updateIntegration` · `updateDeviceTrustAnchor` · `updateLocalFrame` ·
`updateMaintenanceWindow` · `updateAlarmSuppressionWindow`

**出站连接器和 AI 推理。**各自转换了一个更新：`updateConnector` 和 `updateAiProvider`。
原来通过载荷 token 重命名的能力都迁移到[专用重命名变更](#renaming-a-record)，没有被移除。
两者都保留可选 `expectedUpdatedAt`。
分别对 `type`/`config` 和 `kind`/`endpoint` 这一对字段，按记录更新后的值一起验证。
指定其中一个字段时，会重新检查已存储的另一个；使记录无法使用的变更会在写入时拒绝，而非第一次使用时才失败。

**notification-management。**两个 `update*` 变更均已转换：`updateNotificationChannel` 和 `updateNotificationPolicy`。
发送策略前应了解三点：

- **`rules` 可选，省略则规则集完全不变**：保留同样的行，不重建副本。
  以前它必填，每次更新都替换全部规则；只改名也会删除并重建所有规则，省略 `rules` 则会清空策略并返回成功。
  仍可完整替换：发送列表即可。`null` 或 `[]` 都会清空规则集；对列表来说，它们是同一请求的两种写法。
- **`deviceTypeToken` 完全不在更新输入中。**非空值在写入时被拒绝，
  因为派发器跳过按设备类型限定的策略；接受它会得到不投递任何内容却返回成功的策略。
  因此该字段除了无操作外，没有任何可接受请求。它仍在创建输入中，拒绝时会解释原因。
- **接受可选 `expectedUpdatedAt`。**发送最后读取的 `updatedAt`，或更新返回的值；
  如果此后任何人修改策略（包括规则），会拒绝更新且不写入任何内容。省略仍表示最后写入者获胜。

**dashboard-management。**`updateDashboard` 接受 `DashboardUpdateRequest`，完全不携带 token。
特别之处是 `definition`：字段可空是为了能够*省略*，允许只改名而不重发完整文档；
明确的 `null` 会被拒绝，因为无定义的仪表盘无效。保留可选 `expectedUpdatedAt` 前置条件。
完全不指定字段的更新不写入任何内容，连 `updatedAt` 也不写；
但其过时的前置条件仍会被拒绝为过时写入，`extensions.code` 为 `STALE_WRITE`。

**user-management。**每个 `update*` 同样接受专用请求：

`updateRole` · `updateTenant` · `updateTenantTier` · `updateOauthClient` · `updateProfile` ·
`updateTenantRole` · `updateIdpConnection`

**这就是全部更新接口。**没有任何 `update*` 使用对应 `create*` 的输入，
因此本页不再提供供你逐项核对的变更清单。早期版本曾两次提供：
先是未转换功能区名单，后来是因两种约定并存而以签名为准的规则。
两者都在前提消失后过时。现在由覆盖整个 API 的[三种状态](#an-update-replaces-the-whole-record)
和[字段级例外](#where-the-default-does-not-hold)取代。

:::caution[检查具体输入在 Schema 中声明的字段]
一个约定不表示每种输入都接受每个字段。
有些字段有意不在 `*UpdateRequest` 中，有些接受值却拒绝 `null`。
前者以[下载的 Schema](#download-the-schemas)为准，后者由[例外表](#where-the-default-does-not-hold)
和各字段的 Schema 注释说明。参见[更新输入能够表达什么](#what-an-update-input-can-express)。
:::

#### 更新输入能够表达什么 {#what-an-update-input-can-express}

更新*能够*表达的内容，就是其 `*UpdateRequest` 声明的内容。
部分字段有意缺失，例如 `updateNotificationPolicy` 的 `deviceTypeToken`、
`updateEntityGroup` 的 `memberType`、`updateProvisioningProfile` 的 `credentialType`，因为它们没有任何可接受的请求。
其他字段接受值但拒绝 `null`，[例外表](#where-the-default-does-not-hold)和每个字段的 Schema 注释都会说明。
这与变更使用哪种约定无关，因为现在只有一种。

:::note[user-management 的行为已改变]
四个 user-management 更新过去会写入输入声明的所有字段。
重新运行旧客户端前，先阅读 [user-management 变化](#user-management-changes)，从 `updateTenant` 开始。
:::

#### user-management 变化 {#user-management-changes}

`updateRole`、`updateTenant`、`updateTenantTier` 和 `updateOauthClient`
过去会写入其输入声明的每个字段，所以只指定 `name` 的请求会清空其余字段并返回被清空的记录。
首先重新检查 `updateTenant`：省略治理覆盖值过去会**删除**它，因此重命名租户会移除运维人员设置的全部上限。
现在省略保持不变，只有明确的 `null` 才移除。

`updateTenant` 的 `tierToken` 变为可选。
省略则租户保留当前等级；明确的 `null` 被拒绝，因为每个租户必须有等级。

`authorities`、`redirectUris` 和 `scopes` 变为可空列表（`[String!]`，不是 `[String!]!`），因此有了缺失状态：

- 省略则保持不变。
- 发送列表则完整替换。
- `null` 和 `[]` 都表示“清空”。

角色权限可以清空，因为可以创建不授予任何权限的角色。
OAuth 客户端的重定向 URI 和 scope 不可清空：空重定向允许列表不匹配任何地址，客户端永远无法完成授权。

`updateProfile` 现在接受 `request: ProfileUpdateRequest!`，不再直接接受 `firstName` / `lastName` 参数。
只写入发送的名称。名称与其他显示文本一样去除首尾空格；`""`、纯空白值或 `null` 会清除它，读回为 `null`。

#### 已转换变更中值得了解的字段 {#two-fields-on-converted-mutations}

- **必需引用不能清除。**`updateAsset` 的 `assetTypeToken`，以及设备、客户、区域上的同类字段，
  发送值则重新指向实体，不发送则保持原样。明确的 `null` 被拒绝，因为这些实体不能处于“无类型”状态。
  未知 token 也被拒绝，而且完全拒绝：不写入任何内容。
- **`updateDeviceType` 的 `profileToken` *可以*清除**，因为设备类型可以没有[设备配置文件](../concepts/domain-model.md)。
  在旧的完整替换形式下，改类型名称时省略它会**解除配置文件关联**，无声撤销该类型所有设备的位置能力声明并返回成功。
  现在省略保留当前配置文件；`null` 或空 token 会解除关联。
  检测规则可选的 `entityGroupToken` 也可清除，但必须成对操作：
  对 `entityGroupToken` 和 `entityGroupVersion` 都发送 `null`。
  清除一项却保留另一项会被拒绝，因为范围同时需要两项。
- **必需字段即使不是引用，也不能清除。**指标的 `dataType`、凭据的 `credentialType` 和 `enabled`、
  规则的 `definition` 和 `enabled`、围栏的 `geometry`、自动注册配置的 `provisionKey`：
  发送值则修改，省略则保持，明确的 `null` 被拒绝。
  这防止一种不可见失败：把 `enabled: null` 转成 `false` 会禁用凭据或停用规则并返回成功，
  而 `false` 又是完全合法的明确值。
- **省略密钥现在会保留它。**`updateDeviceCredential` 的 `credentialValue` 过去会在任何未重发它的更新中被清空，
  设备会在下次连接时离线，而破坏它的编辑却返回 `200`。自动注册配置的机密根本不能通过更新修改：
  `updateProvisioningProfile` 没有机密字段，`rotateProvisioningProfileSecret` 是替换它的唯一方式。

发送 `metadata` 时会完整替换，`null` 会清除。
它在 Schema 中是不透明 JSON 字符串，而非映射，因此没有按键合并可选；API 从来不能单独定位某个键。

## 自动注册配置 {#provisioning-profiles}

自动注册配置（provisioning profile）的各项操作属于[设备自注册](../guides/device-self-registration.md)。变更操作需要 `device:write`，查询需要 `device:read`；成员资格限定到某个客户的调用方对所有这些操作都会被拒绝。

| 操作 | 作用 |
| --- | --- |
| `createProvisioningProfile` | 创建配置并返回 `{ profile, issuedSecret }`。对使用机密的配置，机密由服务器生成（43 个字符，256 位），这个响应是它出现的唯一位置：平台只存储摘要。请求中没有 `provisionSecret`。证书配置会指定一个信任锚，没有机密，`issuedSecret` 为 `null`。`maxDevices`（至少为 1，省略表示无上限）限制该配置注册的设备数。 |
| `rotateProvisioningProfileSecret(token)` | 替换机密并只返回一次新机密。旧机密立即失效，没有重叠。已注册的设备不受影响。服务器开始生成机密之前创建的配置，也靠它投入使用。证书配置没有机密，因此对其轮换会被拒绝。 |
| `updateProvisioningProfile` | 部分更新。它没有机密字段。`maxDevices` 可以设置，也可以用 `null` 清除。 |
| `revokeProvisionedDevices(profileToken)` | 禁用该配置签发的每一份凭据，终止这些设备的在线会话，并返回禁用的数量。 |
| `resetDeviceProvisioning(deviceToken)` | 删除自注册签发给某台设备的凭据并终止其会话。设备保留其预指定，因此可以再次注册。 |
| `deleteProvisioningProfile(token)` | 只要还有设备持有该配置签发的凭据（包括已吊销的），就会被拒绝（`REFERENCE_VIOLATION`）。 |

在类型上，`ProvisioningProfile` 新增 `maxDevices`、`provisionedDeviceCount` 和 `secretIssued`（在服务器生成机密之前为 false，此时配置处于**需要轮换**状态；证书配置没有机密，因此始终为 false）。设备新增 `expectedProvisioningProfile`（它的预指定），凭据新增 `provisioningProfile`。`createDevice` 和 `importDevices` 接受 `provisioningProfileToken` 来预指定设备，`DeviceSearchCriteria` 接受 `provisioningProfile` 和 `expectedProvisioningProfile`。端点本身是纯 HTTP，在[设备协议参考](./device-protocol.md#self-registration)中说明。

## 入站集成 {#integrations}

集成的各项操作属于[入站集成](../guides/inbound-integrations.md)。变更需要 `device:write`，查询需要 `device:read`；成员资格限定在某个客户范围内的调用方，对所有这些操作都会被拒绝。

| 操作 | 作用 |
| --- | --- |
| `createIntegration` | 创建集成并返回 `{ integration, issuedToken }`。bearer 令牌由服务器生成（43 个字符，256 位），此响应是它唯一出现的地方：平台只存储带密钥的摘要。请求本身没有用于密钥的字段。当租户已拥有其层级允许的集成数量时被拒绝（`LIMIT_EXCEEDED`）。 |
| `rotateIntegrationToken(token)` | 替换 bearer 令牌并只返回一次新令牌。旧令牌立即失效，没有重叠期。 |
| `updateIntegration(token, request)` | 部分更新。令牌和 `type` 都不能更改。`deviceTypeTokens` 会替换范围，且至少需要一个类型；对网络服务器类型，`generic` 会被拒绝。 |
| `deleteIntegration(token)` | 删除集成，并返回此前是否存在。设备上的别名保留。被集成列入范围的设备类型不能删除（`REFERENCE_VIOLATION`）。 |
| `integration(token)`、`integrations(criteria)` | 读取一个集成，或按 `type`、`enabled` 或范围内的 `deviceType` 搜索。bearer 令牌绝不会返回。 |
| `unregisteredIntegrationDevices(criteria)` | 集成收到的、其范围内没有任何设备持有的标识符，按最近出现的时间倒序排列。 |
| `clearUnregisteredIntegrationDevices(integration)` | 清空该列表，并返回删除的行数。 |

在类型上，`Integration` 带有 `undecodedCount`、`lastUndecodedAt`、`lastUndecodedSample` 和 `lastAuthFailureAt`。设备新增 `aliases`（`{scheme, value}` 的列表），`DeviceCreateRequest`、`DeviceUpdateRequest` 以及 `importDevices` 的行都接受 `aliases`。更新时，该列表会替换设备的别名，`null` 或空列表会将其全部移除。`DeviceSearchCriteria` 接受 `alias`。值在写入时会按其方案规范化，因此 DevEUI 以大写形式存储，格式错误的值会被以 `INVALID_VALUE` 拒绝。

`integrationAuth`、`resolveIntegrationDevice`、`recordIntegrationUndecoded` 和 `recordIntegrationAuthFailure` 供接入服务使用。它们要求带有 `device:read` 权限的服务令牌，会拒绝用户的访问令牌。

## 输入验证 {#input-validation}

**Schema 未定义的输入字段会被拒绝。**发送未声明字段会使整个请求失败，
错误明确指出该字段，并建议可能想使用的已声明字段：

```json
{
  "errors": [{
    "message": "Variable \"request\" has invalid value.\nField \"deviceProfileToken\" is not defined by type \"DeviceTypeCreateRequest\". Did you mean \"profileToken\"?"
  }]
}
```

无论值作为查询中的字面量发送，还是通过变量提供，都遵循此规则。

这不只是拼写检查。无声丢弃的字段与已应用的字段无法区分：变更返回成功，
却只得到部分配置的实体，没有任何提示指出值丢失。
拒绝未知字段，才能让成功响应表示整个输入都被理解。

### token 可以包含什么 {#what-a-token-may-contain}

每个实体 token 和租户 ID 都必须匹配：

```
^[A-Za-z0-9][A-Za-z0-9_-]*$
```

即字母（大小写均可）、数字、连字符和下划线，以字母或数字开头，最多 128 个字符。
其他内容在创建*和*更新写入时都会被拒绝，而且在任何存储之前拒绝。

这是安全规则，而不是风格要求，因此范围很窄。
token 会拼入基础设施命名空间：租户 ID 成为 NATS subject 中按 `.` 拆分还原的片段，
设备 token 成为 MQTT 主题片段。`.` 会改变 subject 分段，`*`、`>`、`+` 和 `#`
会注入能够**跨租户**匹配的通配符。有意允许大写，因为设备序列号、VIN 等机器提供的标识符通常大写。

集成者最常想到的标识符恰好会被拒绝：`sensor.001`、MAC 地址 `AA:BB:CC:DD:EE:FF`、
`plant/line-2`、任何带空格的内容。**把这些放进 `externalId`。**
它是不透明值，没有格式约束，存在时在租户内唯一。
为实体选择一个 token，并在旁边保留设备原有标识符。

控制台按每实体类型的模板自动生成 token，所以这种问题在那里很少出现，主要影响 API 和脚本化自动注册。

### 必须唯一的值 {#unique-values}

某些值必须唯一：租户内的 token、设备 `externalId`、配置文件内的命令键、身份电子邮件、
每个身份与租户之间唯一的成员关系。导致重复的创建、更新或重命名会被拒绝，
错误的 `extensions.code` 为 `CONFLICT`：

```json
{
  "errors": [{
    "message": "the request conflicts with an existing record: a value that must be unique is already in use",
    "path": ["createDeviceType"],
    "extensions": { "code": "CONFLICT" }
  }]
}
```

按代码而非消息分支。如果服务有更具体的说明，例如重命名为已占用 token，消息会使用自己的句子，但代码相同。
数据库自身的冲突文本会被上面的句子取代，所以消息不暴露数据库索引或列名称。
服务自己的说明可能重复你发送的 token。

`CONFLICT` 通常表示写入时某个值违反了唯一性要求。这个值通常由你提供，也可能由服务器分配，
例如两次并发发布争用同一记录的下一个版本号。这时重试可能成功。
仅凭该代码不能认定你请求的记录已经存在。如果唯一性要求只涉及你提供的值，例如正在创建的租户 token，冲突说明该值已被占用。
如果你用同一个快照令牌请求不同的组或版本，也会收到 `CONFLICT`。

一些类似的拒绝不携带 `CONFLICT`：

- 因读取后记录发生变化而拒绝保存（“modified by another writer; reload and try again”）是过时写入，不是重复。
- 已删除租户的 token 永久停用。当前服务会以 `TENANT_DELETED` 拒绝使用该 token 创建租户。与现有租户完全相同的 token 仍返回 `CONFLICT`。
- 用已有 token 创建命令不会拒绝，而是返回原命令。参见[发送命令](../guides/sending-commands.md#issue-it)。
- 删除仍被其他记录引用的记录会携带 `REFERENCE_VIOLATION`。参见[引用或值被拒绝](#reference-and-invalid-values)。

对设备属性的写入如果发现其中某个属性被另一次写入占用，并且在五次短暂重试后仍然如此，会被拒绝，并将 `errors[*].extensions.code` 设为 `ATTRIBUTE_WRITE_BUSY`。它可能来自 `setEntityAttribute`、`deleteEntityAttribute`、`restoreDeviceConfiguration` 和 `copyDeviceConfiguration`。此时没有写入任何内容，可以安全地重试该请求。在升级滚动进行期间最可能出现这种情况，因为尚未升级的 pod 可能正在写入同一个属性。

如果更新的前置条件（例如 `expectedUpdatedAt`）与记录不再一致（即在你读取之后有人修改了它），该更新会被拒绝，并将 `errors[*].extensions.code` 设为 `STALE_WRITE`。所有服务都以这种方式响应过时写入：连接器、仪表盘、AI 提供方、通知策略、客户类型、实体组、角色和告警均是如此。不会写入任何内容，消息与引入该代码之前相同：`<记录> was modified by another writer; reload and try again`，例如 `dashboard was modified by another writer; reload and try again`。`CONFLICT` 可能表示唯一值冲突，从不用于过时写入。请根据代码而非消息文本分类；`@devicechain/client` 中的 `isStaleWrite(err)` 会这样做，并在较旧的服务器上回退为匹配消息。控制台在所有带前置条件的保存中都会识别该代码。

### 引用或值被拒绝 {#reference-and-invalid-values}

另外两种拒绝也使用相同响应方式，各有自己的代码。

`REFERENCE_VIOLATION` 表示写入因记录间的引用关系被拒绝。

删除仍被其他记录引用的记录会这样拒绝，例如设备类型仍使用的设备配置文件、
设备仍使用的设备类型、租户仍采用的等级、仍有成员关系的租户、仍有授权的 AI 提供商、
策略规则仍引用的通知渠道。消息由服务自行生成，说明哪些内容仍引用记录，可能重复你发送的 token：

    entity is still referenced and cannot be deleted: 1 device type(s) reference device profile "rover"

删除或重新分配仍然引用该记录的内容后，再重试。

如果写入被数据库而非服务自身检查拒绝，消息为：

    the request refers to a record that does not exist, or removes one that other records still refer to

当检查与写入之间记录变化时可能发生，例如写入引用的记录在执行期间被删除。
重新加载后重试，就会得到服务自己的说明，或写入成功。
如果相同请求持续收到此响应，说明 API 中看不到的内容仍引用该记录。
请附上请求时间报告，服务器日志会记录导致拒绝的引用。

指定不存在记录的写入，通常在写入前被服务查询拒绝，携带 [`NOT_FOUND`](#not-found) 而不是此代码。
只有该记录在写入进行期间被删除时，才携带 `REFERENCE_VIOLATION`。

`INVALID_VALUE` 表示请求包含记录不允许的值，而服务未在写入前发现。消息为：

    the request contains a value this record does not allow

请修改该值。重复发送相同请求通常仍会得到相同响应。

两种情况都会替换数据库自身文本，因此这两句话不包含表、列或约束名称，也不重复发送的值。
两种代码都不是 `CONFLICT`，所以把 `CONFLICT` 当作“记录已存在”的代码不会把它们当作成功。
同时涉及唯一值和其中一种问题的拒绝，会携带 `REFERENCE_VIOLATION` 或 `INVALID_VALUE`，绝不携带 `CONFLICT`，
消息使用对应代码的句子，而非值已占用的句子。

### 记录不存在 {#not-found}

因所指定的记录不存在（或在你的租户中不存在）而被拒绝的操作，会将 `extensions.code` 设为 `NOT_FOUND`：

```json
{
  "errors": [{
    "message": "record not found",
    "path": ["cancelCommandBatch"],
    "extensions": { "code": "NOT_FOUND" }
  }]
}
```

请根据代码而非消息进行判断，服务可能会在消息前加上它当时正在执行的操作。
少数操作会用自己的代码说明缺少的是什么（例如 `ARTIFACT_NOT_FOUND`），这些操作保留自己的代码。

### 无权执行的操作 {#forbidden}

因你无权执行而被拒绝的操作，会将 `extensions.code` 设为 `FORBIDDEN`。你的令牌有效，但不具备该操作所需的权限：

```json
{
  "errors": [{
    "message": "forbidden: missing required authority",
    "path": ["deleteDevice"],
    "extensions": { "code": "FORBIDDEN" }
  }]
}
```

没有有效令牌时，响应会有所不同。无效或已过期的令牌会在任何操作执行之前以 HTTP 401 被拒绝。
如果你省略令牌，管理和设置端点也会返回 HTTP 401。在租户端点上，需要令牌的操作可能会失败，消息以 `unauthenticated` 开头，且不带代码。

对同一操作而言，拒绝优先于其他任何响应。如果你无权执行某个操作，即使它指定的记录不存在，你得到的也是 `FORBIDDEN`，因此响应不会透露该记录是否存在。
部分拒绝会附带 `extensions.reason` 说明原因。请根据 `code` 进行判断，并把 `reason` 视为补充信息：没有原因的 `FORBIDDEN` 同样是拒绝。

### 访问权限仅限部分客户时 {#limited-access}

租户成员的访问权限可以仅限于该租户的部分客户。设备通过一条指向客户的受跟踪关系归属于该客户，例如内置的 `assigned` 关系：调用 `claimDevice` 时如果不指定 `relationshipType`，写入的就是这种关系。下表列出访问权限受限的成员可以查看的数据和执行的操作：

| 操作 | 访问权限受限的成员能看到的内容 |
| --- | --- |
| `devices`、`devicesById`、`devicesByToken`、`devicesByExternalId` | 这些客户当前拥有的设备。设备一旦转给其他客户，就会立即从列表中消失。如果你在 `devices` 中使用 `provisioningProfile`、`expectedProvisioningProfile` 或 `alias` 过滤，查询会返回 `FORBIDDEN`，原因为 `SCOPE_UNSUPPORTED`。 |
| `customers`、`customersById`、`customersByToken` | 仅成员自己的客户记录。 |
| `alarms`、`alarmsById`、`alarmsByToken`、`alarmStream` | 设备属于其中某个客户期间产生的告警。 |
| `acknowledgeAlarm`、`acknowledgeAlarms`、`clearAlarm` | 同样的这些告警。 |
| `alarmDispositions` | 设备属于这些客户之一期间触发的告警周期的标注。`setAlarmDisposition` 会被拒绝：标注是租户衡量其规则的基准事实。 |
| `events`、`measurementEvents`、`locationEvents`、`alertEvents`、`bucketedMeasurements`、`measurementStream` | 设备属于其中某个客户期间记录的事件。客户保留其拥有设备期间的历史，看不到此前的历史。 |
| `deviceStates`、`deviceStatesByDeviceToken`、`deviceStatesByExternalId`、`latestMeasurements`、`droppedMeasurements`、`latestLocation`、`latestLocations` | 这些客户当前拥有的设备的实时状态、最新读数和最后已知位置。设备转给其他客户后，其实时状态随之转移，无需等待设备再次上报。`latestLocation` 和 `latestLocations` 还需要 `location:read`，只读基线权限不包含该权限。 |
| 区域和资产 | 如果你有 `device:read` 权限，就可以查看可见设备所在的区域，以及这些设备归属的资产。 |
| 设备类型、设备配置文件及其版本、指标和命令定义、客户类型 | 全部可见，因为这些是配置。只能读取，不能修改。 |

成员看不到的记录，其响应与不存在的记录完全相同：要么不出现在列表中，要么操作返回 `NOT_FOUND`。针对不属于这些客户的设备发起的 `measurementStream` 订阅会被接受，但不会推送任何内容。不支持受限访问的操作会返回 `FORBIDDEN`，且 `extensions.reason` 为 `SCOPE_UNSUPPORTED`。

`measurementStream(deviceTokens: [String!], name: String)` 可在一次订阅中接受最多 1000 个设备令牌，重复令牌会被忽略。列表不能为空，也不能与 `deviceToken` 同时使用。省略这两个设备参数可接收所有设备的读数。每条读数仍应用相同的访问范围和名称过滤条件。

设备不属于任何客户期间记录的事件，访问权限受限的成员看不到。在此版本之前产生的告警同样看不到：告警从此版本开始才记录其所属客户。设备在此版本之前的实时状态，要等设备再次上报或更换所有者后才可见。告警保留其产生时的所属客户，因此客户出售设备后，仍能看到其拥有该设备期间产生的告警，包括仍处于活动状态的告警。

由于这些记录通过令牌指向客户，已删除客户的令牌会被停用：租户中的其他客户都不能再使用它，否则新客户的成员会把已删除客户的告警、命令、更新分配、共享仪表板和事件历史当作自己的。用已停用的令牌调用 `createCustomer` 会返回 `INVALID_VALUE`，消息会说明该令牌已停用。请换一个令牌。只有删除整个租户时，令牌才会被释放。如果该令牌上的客户仍然存在，则与以前一样返回 `CONFLICT`。

### 访问权限仅限某个组时 {#limited-to-a-group}

成员的访问权限也可以仅限于某个实体组，或同时限于若干组和客户。该组必须是访问范围：即拥有 `device:write` 的人通过 `setEntityGroupAccessScope` 设为访问范围的、已发布的设备动态组。每个租户最多 32 个。不是访问范围的组不会给仅限于它的成员任何访问权限。

仅限某个组的成员能看到该组当前活动版本中的设备，并且只在设备位于组内期间可见。组成员关系随设备的共享属性变化，因此属性变化使设备进入组时，无需编辑该成员即可看到它；设备移出组后则不再可见。发布组的新版本或回滚版本，也会以同样方式改变这一集合。上表中的操作对组的处理与对客户相同：设备在组内期间记录的事件、告警、命令和更新分配始终可见，实时状态随设备变化。`entityGroupsByToken` 只返回该成员自己的组，不返回其他组，以便客户端能说出该成员被限定于什么；组的 `members` 和 `versions` 会被拒绝。

仪表板可以像与客户共享那样与访问范围组共享：`shareDashboard` 在客户之外接受 `{ kind: GROUP, token: "..." }`，之后限定于该组的成员即可在列表中看到并打开它。所指定的每个组都必须存在于该租户中且是访问范围。不存在的组与存在但不是访问范围的组，都以相同的消息返回 `NOT_FOUND`，且不做任何更改。与某个组的共享在该组之后不再是访问范围时会被保留。

已删除组的令牌与客户令牌一样会被停用，因为成员的访问权限和这些记录都通过令牌指向该组。用已停用的令牌调用 `createEntityGroup` 会返回 `INVALID_VALUE`。

### 创建租户 {#creating-tenants}

在实例管理 API 中，省略 `createTenant.request.token` 或传入 null 会生成一个 UUIDv4。
每次提交这类请求都可能创建一个独立的租户。如果客户端可能重试，请在首次请求前生成并保存自己的 UUID，并在重试时发送同一个值。
与现有租户 ID 完全相同时，返回 `CONFLICT`。仅大小写不同时，返回 `TENANT_TOKEN_CASE_MISMATCH`。
已退役的 ID 会返回 `TENANT_DELETED`。旧版本的 API Pod 仍在处理请求时，请显式指定 ID。

### 管理租户时的拒绝 {#tenant-administration-refusals}

租户自己的管理员通过 user-management 的租户 API（`inviteMember`、`setMemberRoles`、`setMemberScope`、`setMemberAccess`、`setMemberEnabled`、`removeMember`、`createTenantRole`、`updateTenantRole`、`deleteTenantRole` 等）管理该租户的成员、邀请和角色。这些操作使用各自的代码拒绝请求，因此客户端无需读取消息就能判断原因：

| `extensions.code` | 含义 |
| --- | --- |
| `ESCALATION` | 该更改会授予你自己并不拥有的权限：你定义或分配的角色只能包含你拥有的权限，租户角色只能包含租户级权限，并且你不能更改拥有你所没有的权限的成员。 |
| `SELF_MODIFICATION` | 该更改针对你自己的成员关系。任何人都不能通过此 API 更改自己的角色、范围或状态，也不能移除自己。 |
| `LAST_ADMIN` | 该更改会使租户中不再有任何已启用、可查看整个租户且能管理成员的成员。 |
| `MANAGED_BY_IDP` | 该成员关系由租户的身份提供商管理，只能在那里更改。 |
| `READ_ONLY` | 该角色属于实例运营者。它可以在你的租户中分配，但你的租户不能更改它。 |
| `INVALID_INVITATION` | 该邀请码无法使用。所有原因（未知、已过期、已撤销、已使用，或由非受邀者提交）都使用同一个代码，因此无法据此探测具体原因。 |

访问权限仅限于租户部分客户的成员，在上述所有操作中都会收到带有原因 `SCOPE_UNSUPPORTED` 的 `FORBIDDEN`。查询其他租户的成员会得到 `NOT_FOUND`，与查询不存在账户的地址完全相同。

对成员的更改（包括从其身上移除某些内容：缩小其范围、移除某项权限、禁用或移除该成员）会在该成员下次刷新令牌时生效，默认最多等 15 分钟。如果访问范围限于客户或组，最多等 5 分钟。若实例设置的有效期更短，则以该有效期为准。每次刷新都会读取成员资格的当前状态，因此下一个访问令牌携带的是缩小后的授权；已禁用或已移除的成员在你的租户中的刷新会被拒绝。已经签发的访问令牌会继续有效，直到过期。该成员在其他租户中的会话不受影响。

## 使用双重身份验证登录 {#two-factor-sign-in}


设有[双重身份验证](../guides/two-factor-authentication.md)的账号无法从 `login` 获得令牌。密码正确时，`login` 以错误码 `MFA_CHALLENGE` 失败，并在 `extensions` 中携带一个质询；在客户端把代码发给 `verifyMfa` 之前不会签发任何东西。**只处理 `login` 成功情形的客户端，对这些账号现在会失败**，得到一个错误，而不会拿到不该拿到的令牌。

```json
{
  "errors": [{
    "message": "a second factor is required to finish signing in; send the challenge and a code to verifyMfa",
    "path": ["login"],
    "extensions": {
      "code": "MFA_CHALLENGE",
      "challenge": "...",
      "expiresAt": "2026-10-27T12:05:00Z",
      "methods": ["TOTP", "RECOVERY_CODE"]
    }
  }],
  "data": null
}
```

```graphql
mutation Verify($challenge: String!, $code: String!) {
  verifyMfa(challenge: $challenge, code: $code) {
    identityToken
    memberships { tenant }
  }
}
```

`verifyMfa` 返回与 `login` 相同的内容，客户端像以前一样继续调用 `selectTenant`。`code` 是六位应用代码或恢复码（`ABCD-EFGH-JKMN-PQRS`，大小写均可，带不带连字符均可）。质询有效期五分钟，允许五次尝试，只能完成一次登录。

**会话内加强验证。** 代理批准或放宽策略返回 `STEP_UP_REQUIRED` 时，在 `Authorization: Bearer ...` 中发送自己的租户访问令牌，并提供控制台自己的刷新令牌及新的身份验证器验证码：

```graphql
mutation StepUp($refreshToken: String!, $code: String!) {
  stepUp(refreshToken: $refreshToken, code: $code) {
    accessToken
    refreshToken
    expiresAt
  }
}
```

`stepUp` 返回与 `refresh` 相同的 `AuthToken` 令牌对。保存两个替换令牌后重试操作。会话标识符和纪元保持不变，`mfa_time` 更新；普通刷新不会更新因素验证时间。两个令牌必须属于同一用户名和租户。代理、服务、身份和刷新令牌不能授权此操作；OAuth 刷新令牌不能用于指定会话。已结束的会话和纪元已轮换的会话都会被拒绝。

只接受 TOTP 验证码。恢复码会被拒绝，**既不校验，也不消耗**。验证码错误、被重放或因锁定而被拒绝时，都会返回 `invalid code`，并与登录共用同一套因素锁定机制。验证码错误后，刷新令牌仍可使用。每个请求只允许验证一次。单点登录会话返回 `STEP_UP_SSO`，未设置验证因素的账号返回 `MFA_NOT_ENROLLED`。控制台的审批对话框会在保持登录的情况下完成验证，并提示你重试。只有在该变更操作不可用时，才会提供重新登录的选项，包括服务器版本较旧、网络或存储故障、使用单点登录或尚未设置验证因素的情况。


这些操作位于 user-management 端点。`mfaStatus`、`beginTotpEnrollment`、`confirmTotpEnrollment`、`regenerateRecoveryCodes` 和 `disableTotp` 以参数形式接收身份令牌（不放在 `Authorization` 头中），而不是租户令牌。`verifyMfa` 不接收令牌。租户平面的 `setTenantMfaRequired` 使用租户访问令牌，需要 `member:write`，且调用者不能带有范围限制。`resetIdentityMfa` 和管理 API 的 `setTenantMfaRequired` 位于管理 API，需要 `user:write`：

| 操作 | 作用 |
|---|---|
| `mfaStatus` | 该因素是否已开启、何时设置、还剩多少恢复码。 |
| `beginTotpEnrollment` | 开始设置：返回 `otpauth://` URI 和密钥。需要密码。 |
| `confirmTotpEnrollment` | 证明应用持有密钥，开启该因素，**一次性**返回十个恢复码和一个新的登录会话（`auth`）。开启会结束该账号的所有会话，包括调用者自己的：传入的身份令牌会失效，因此请继续使用返回的 `auth`。 |
| `regenerateRecoveryCodes` | 替换恢复码。需要密码和一个代码。 |
| `disableTotp` | 关闭该因素并结束所有会话，包括调用者的会话。需要密码和一个代码。 |
| `setTenantMfaRequired` | 对租户的密码登录要求该因素。在租户平面上需要 `member:write`，且不能低于层级的下限。在管理 API 上需要指明租户。 |
| `resetIdentityMfa` | 管理 API。移除某个身份的因素。存在尚未清除的验证码输错记录时要求提供 `newPassword`。 |

`Membership.mfaRequired` 和成员列表的 `mfaEnabled` 让客户端知道会发生什么。进入要求该因素的租户的登录会被拒绝，并返回下列错误码之一。

### 错误码 {#two-factor-error-codes}

该集合是封闭的。错误的代码、被重放的代码，以及因锁定而被拒绝的代码，得到的是同一个回答"invalid code"，没有各自的错误码，因此回答不会成为判断依据。

| `extensions.code` | 出现位置 | 含义 |
|---|---|---|
| `MFA_CHALLENGE` | `login` | 密码正确，需要输入代码。质询位于 `extensions` 中。 |
| `MFA_CHALLENGE_EXPIRED` | `verifyMfa` | 质询未知、已过期、已用完，或已因密码变更而失效。请重新登录。 |
| `MFA_REQUIRED` | `selectTenant`、刷新 | 租户要求第二因素，本次登录没有使用，而账号设有该因素。请重新登录并输入代码。 |
| `MFA_ENROLLMENT_REQUIRED` | `selectTenant`、刷新 | 同上，但账号尚未设置。请先用 `beginTotpEnrollment` 设置。 |
| `MFA_ALREADY_ENROLLED` | `beginTotpEnrollment` | 已开启一个因素。请先关闭。 |
| `MFA_NOT_ENROLLED` | `regenerateRecoveryCodes`、`disableTotp` | 没有因素。 |
| `MFA_RESET_NEEDS_PASSWORD` | `resetIdentityMfa`（管理 API） | 账号存在尚未清除的验证码输错记录；重置时请同时提供 `newPassword`。 |

尝试次数过多的错误不带错误码，与登录[退避](#sign-in-backoff)相同。`verifyMfa`、`beginTotpEnrollment`、`confirmTotpEnrollment`、`regenerateRecoveryCodes` 和 `disableTotp` 各会消耗请求的一次[凭据检查](#credential-checks-per-request)，密码和代码合起来算一次。`mfaStatus`、`setTenantMfaRequired` 和 `resetIdentityMfa` 不消耗。C# SDK 把质询报告为 `MfaRequiredException`；参见[双重身份验证](../guides/two-factor-authentication.md#csharp)。

## 请求限制 {#request-limits}

每个 GraphQL 端点都会在执行前拒绝过大或工作量过多的请求。
例外是执行时间上限（到期时会取消已在运行的工作）和凭据检查上限，后者在执行期间生效，参见[每请求凭据检查](#credential-checks-per-request)。

所有服务使用相同限制，可通过表中环境变量逐服务修改。
值缺失、不是数字或小于 1 时回退到默认值；这些限制都不能关闭。

| 限制 | 默认值 | 变量 | 拒绝内容 |
| --- | --- | --- | --- |
| 请求正文 | 4 MiB | `DC_GRAPHQL_MAX_BODY_BYTES` | 整个 HTTP 正文，包括变量。返回 HTTP 400。 |
| 执行时间 | 60 秒 | `DC_GRAPHQL_EXEC_TIMEOUT`（整数秒） | 到达期限时仍在运行的查询或变更会被取消，正在进行的数据库语句也一并取消；响应中带有错误。不适用于订阅。客户端还必须在 30 秒内送达请求正文。 |
| 查询长度 | 100,000 字节 | `DC_GRAPHQL_MAX_QUERY_LENGTH` | 查询字符串本身。 |
| 嵌套深度 | 15 | `DC_GRAPHQL_MAX_DEPTH` | 超过此深度的嵌套选择。 |
| 每查询根字段数 | 20 | `DC_GRAPHQL_MAX_QUERY_ROOT_FIELDS` | 顶层字段数超过此值的查询操作。 |
| 每变更根字段数 | 5 | `DC_GRAPHQL_MAX_MUTATION_ROOT_FIELDS` | 顶层字段数超过此值的变更操作。 |
| 查询成本 | 100,000 | `DC_GRAPHQL_MAX_QUERY_COST` | 成本超过此值的操作，见[查询成本](#query-cost)。 |
| 同一字段的名称数 | 20 | `DC_GRAPHQL_MAX_FIELD_ALIASES` | 在任一层级以超过此数的名称（别名）选择同一字段的操作。 |
| 每请求凭据检查数 | 1 | `DC_GRAPHQL_MAX_CREDENTIAL_CHECKS` | 一次请求中超过此数的密码检查，见[下文](#credential-checks-per-request)。 |

除了正文限制、执行时间限制和凭据检查限制，被拒绝的请求会返回 HTTP 200，`errors` 中只有一项，无 `data`，且不执行任何内容。在执行时间截止时被取消的请求已经开始运行，因此响应会为被中断的工作返回一个错误。
凭据检查限制只拒绝超限检查，各自返回错误，其他请求内容仍执行。
根字段拒绝携带 `extensions.code: TOO_MANY_ROOT_FIELDS`：

```json
{
  "errors": [{
    "message": "mutation (anonymous) selects 6 root fields; the maximum is 5",
    "extensions": { "code": "TOO_MANY_ROOT_FIELDS" }
  }]
}
```

**根字段按响应键计数：**

- 每个别名算独立字段。
- 通过片段到达的字段，与直接展开书写一样计数。
- 重复的相同键算一个字段。
- 不评估 `@skip` 和 `@include`，因此条件字段无论是否执行都计数。
- 文档中每个操作都计数，不仅是 `operationName` 选择的操作。
- 规则同时适用于 WebSocket 和 HTTP。

变更限制更严格，因为变更字段依次执行。
否则一个请求可以包含数百个昂贵变更的别名副本。
控制台、仪表盘应用、SDK、`dcctl` 和 MCP 服务器每个请求发送一个变更字段，最多两个查询字段。
根字段限制只计算顶层字段；顶层以下的工作量由查询成本限制。

### 查询成本 {#query-cost}

每个操作（包括订阅）在执行前都会计算成本，成本超过 `DC_GRAPHQL_MAX_QUERY_COST`（默认 100,000）时被拒绝：

- 每个选择的字段成本为 1。
- 在返回一页结果的字段下选择的所有内容，成本乘以该页的行数。页大小取请求在查询或变量中指定的值。
  省略的页大小按 Schema 为其声明的默认值计算。未声明默认值时按 1,000 计算。
  不是正数或超过 1,000 的页大小按 1,000 计算。
- 在接受列表（例如令牌列表）的查找字段下选择的所有内容，成本乘以列表长度。
- 按实际执行的方式计算成本：通过片段到达的字段与直接展开书写一样计数；被 `@skip` 或 `@include`
  排除的选择不计成本；作为同一个字段执行的字段（名称、别名和参数相同，重复书写或经多个片段到达）只计一次。

例如，一页 100 台设备、每台 5 个字段，成本约为 600。控制台、仪表盘应用、SDK、`dcctl` 和 MCP
服务器发送的成本最高的文档，在其可请求的最大页大小下成本约为 72,000。

拒绝时 `extensions.code` 为 `QUERY_TOO_COSTLY`。在任一层级以超过 `DC_GRAPHQL_MAX_FIELD_ALIASES`
个名称（默认 20）选择同一字段的操作，以 `TOO_MANY_ALIASES` 拒绝。要降到成本限制以下，请请求更小的页或更少的嵌套字段。
每个服务在 `devicechain_graphql_work_refused_total` 指标中统计这些限制和根字段限制拒绝的请求，
标签为 `limit="root_fields"`、`"cost"` 或 `"aliases"`。

### 列表、输入和聚合的大小限制 {#size-bounds}

除上述请求形态限制外，部分读取和输入还有大小限制。除版本历史分页及下表注明的错误码外，
超出限制的请求会被拒绝，`extensions.code` 为 `LIMIT_EXCEEDED`；请缩小请求后重新发送。
版本历史默认最多返回 1,000 条，较大的限制值会被收窄为 1,000。大小按字节而非字符计算。

| 限制 | 数值 | 适用于 |
| --- | --- | --- |
| 审计执行者筛选条件 | 256 B | 租户平面 `AuditEventSearchCriteria` 和管理平面 `AdminAuditEventSearchCriteria` 中的 `actor`。 |
| 仪表板名称搜索文本 | 256 B | `dashboards` 的 `DashboardSearchCriteria.name`，按去除首尾空白之前的 UTF-8 字节数计算。 |
| 属性键 | 128 B | `setEntityAttribute` 的 `attrKey`。 |
| 属性值 | 64 KiB | `setEntityAttribute` 的 `value`，无论声明的类型是什么。 |
| 规则定义 | 256 KiB | 检测规则的 `definition`，创建和更新时均适用。 |
| 规则编排图 | 256 KiB | 检测规则的 `authoringGraph`，创建和更新时均适用。 |
| 每次验证的规则数 | 1,000 | `validateDetectionRules` 的 `rules`。发布包含超过 1,000 条已启用检测规则的设备配置文件时，也会以相同方式拒绝。 |
| 版本历史 | 每次调用 1,000 条 | `deviceProfileVersions`、`entityGroupVersions`、`assetTypeVersions`：最新的在前。省略 `limit` 时默认为 1,000；较大的值会被收窄为 1,000。用 `offset`（默认 0）翻页。`limit` 小于 1 或 `offset` 为负时会被拒绝，错误码为 `INVALID_VALUE`。 |
| 每次聚合的时间桶数 | 10,000 | `bucketedMeasurements`：时间范围除以 `intervalSeconds`，向上取整。 |
| 每次聚合的行数 | 50,000 | `bucketedMeasurements`：时间桶数乘以返回的测量名称数。指定 `name` 过滤时为一个名称；未指定时为符合该读取过滤条件的所有不同测量名称。 |
| 每次查找的键数 | 1,000 | 传给 `…ByToken`、`…ByExternalId` 等批量查询的令牌、外部 ID 或告警令牌列表（设备状态、最新位置、命令、命令批次、通知渠道、策略和状态）。 |
| JSON 输入大小 | 64 KiB | 以 JSON 形式发送的每个元数据、属性、配置、载荷或收件人值。命令的载荷和元数据会以 `PAYLOAD_TOO_LARGE` / `METADATA_TOO_LARGE` 拒绝（参见[发送命令](../guides/sending-commands.md)）。 |
| 计算指标回填状态 | 5 项 | `calculatedMetricBackfills` 的 `statuses`，重复项也计入上限。超过上限的列表会在执行任何查询前被拒绝；通过检查的列表会去重。 |
| 每条通知规则的收件人数 | 100 | 通知策略规则的 `recipients` 列表。 |
| 每个通知策略的规则数 | 100 | 创建或更新策略时提供的一个 `rules` 列表。未提供 `rules` 的更新会保留已存储的规则集。 |
| OAuth 客户端重定向 URI | 16 项，每项 2,048 B | `createOauthClient` 和 `updateOauthClient` 的 `redirectUris`。 |
| OAuth 客户端作用域 | 16 项，每项 64 B | `createOauthClient` 和 `updateOauthClient` 的 `scopes`。 |
| 租户层级 | 100 个层级，每个令牌 128 B | 层级目录（`createTenantTier` 拒绝第 101 个层级）以及 `reorderTenantTiers` 的 `orderedTokens`，后者必须列出所有层级。 |
| 管理端角色与权限列表 | 100 项 | `createRole` 和 `updateRole` 的 `authorities`；`createIdentity` 的 `systemRoles`；`setSystemRoles`、`addMembership` 和 `setMembershipRoles` 的 `roleTokens`。 |
| 密码 | 72 B | `createIdentity` 和 `setPassword` 的 `password`：过长的密码会被拒绝，而不是被悄悄截断。 |

`bucketedMeasurements` 还要求提供 `startTime`；`endTime` 默认为当前时间。

命令键受令牌语法限制为 128 字节，这也是可入队的最长命令名称。

### 仅接受 GraphQL 语法 {#graphql-syntax-only}

**文档必须使用 GraphQL 自身语法。**包含以下任一内容的文档会因语法错误被拒绝，不执行任何内容：

- `//` 或 `/* */` 注释。应使用 `#` 注释。
- 反引号字符串或单引号字符。
- 结束 `"""` 紧跟反斜杠的块字符串，即 `\"""` 转义。
  此转义符合 GraphQL 规范，但服务器从未按规范读取它，因此应通过变量发送此类文本。
- 字符串后直接紧跟引号，例如 `"x""y"`。
  GraphQL 将它解读为两个相邻字符串；服务器过去会把它误读为块字符串开始。只有 `"""` 才能开始块字符串。

WebSocket 同样遵循此规则：服务器无法读取的订阅会得到语法错误，而非[仅订阅提示](#subscriptions-over-websocket)。

### device-management 的数量上限 {#device-management-count-ceilings}

有两类集合每次都会被完整读取，因此各自设有成员数量上限。会使集合超过上限的写入将被拒绝，
`extensions.code` 为 `LIMIT_EXCEEDED`，且不会存储任何内容。读取从不截断：已经超过上限的所有者
保留全部行，每次读取都返回全部。删除行后即可重新腾出空间。

| 上限 | 数值 | 适用范围 |
| --- | --- | --- |
| 每台设备的跟踪关系数 | 256 | 源为同一台设备、且关系类型为跟踪类型的关系，适用于 `createEntityRelationship`、`createEntityRelationships` 和 `claimDevice`，以及把 `tracked` 设为 true 会使某台设备超过上限的 `updateEntityRelationshipType`。一次 `createEntityRelationships` 调用最多包含 1,000 条关系。事件解析处理每个事件时都会读取该设备的全部跟踪关系。 |
| 每个设备配置文件的定义数 | 每种 1,000 | 指标定义、命令定义和检测规则，各自单独计数，适用于 `createMetricDefinition`、`createCommandDefinition` 和 `createDetectionRule`。 |

服务以直方图形式导出 `devicechain_devicemanagement_tracked_relationships_per_device`（每次从数据库加载设备的跟踪集合时记录）和
`devicechain_devicemanagement_profile_children`（带 `kind` 标签：`metric`、`command` 或 `rule`），记录读取到的规模，便于了解真实数据距离上限有多近。

### 每请求凭据检查 {#credential-checks-per-request}

无论如何书写，一次请求只能检查有限个密码，默认一个。
限额以内的 `login` 字段正常执行。同一请求中其余 `login`（例如另一个别名）不执行：
不检查密码，不查询内容，也不记录审计日志。
它会得到自己的错误，而非密码是否正确的结果；其他字段仍返回数据：

```json
{
  "errors": [{
    "message": "this request has already made its credential checks; send one sign-in per request",
    "path": ["a2"],
    "extensions": { "code": "TOO_MANY_CREDENTIAL_CHECKS" }
  }]
}
```

这不依赖文档的写法，所以通过根字段限制的文档仍受约束。
拒绝发生在查看电子邮件地址之前，因此账户是否存在都得到同样结果。
DeviceChain 提供的每个客户端每次请求只发送一次登录，所以不受影响。

`DC_GRAPHQL_MAX_CREDENTIAL_CHECKS` 可以逐服务提高限额，与其他限制一样不能关闭。
拒绝计入 `devicechain_usermanagement_credential_checks_total`，标记 `outcome="request_budget"`。

### 登录退避 {#sign-in-backoff}

失败的密码登录会减缓针对同一电子邮件地址的后续尝试，适用于 `login` 和 OAuth 登录表单。

- 每个地址最初五次失败尝试立即评估。
- 之后等待 1 秒才评估下一次，然后 2 秒、4 秒，逐次翻倍，最多 5 分钟。
- 成功登录会重置计数；最后一次被评估的尝试之后安静 10 分钟也会重置。

计数属于输入的地址，无论该地址是否存在账户，因此延迟不会泄露已注册地址。
服务的所有副本共用该计数。

:::warning 知道地址的人可以阻止其所有者登录
只要有人持续向一个地址提交错误密码，所有者即使提供正确密码也会因限流被拒绝。
攻击停止后，最多经过一次不超过 5 分钟的等待，所有者就能重新登录。
参见[让地址持续处于退避状态](#holding-an-address-at-the-backoff)。
:::

#### 让地址持续处于退避状态 {#holding-an-address-at-the-backoff}

计数按地址保留，不按地址与网络位置组合保留，避免攻击者通过多台机器分散猜测而取得新额度。
代价是任何知道电子邮件地址的人都可以持续为它提交错误密码。
持续这样做时，每个评估机会都由他们占用，所有者即使密码正确也被限流拒绝。
这不是永久锁定。`devicechain_usermanagement_credential_checks_total` 的
`outcome="throttled"` 指标显示账户何时以这种方式被阻止。

#### OAuth 客户端密钥 {#oauth-client-secrets}

**OAuth 客户端密钥不实施退避。**管理 API 创建的客户端密钥具有 256 位随机性，无法通过猜测找到，
而客户端 ID 是公开的，出现在每个授权 URL 中。对客户端密钥实施退避不能保护它，
反而让任何人都能阻止某个机密客户端，进而阻止通过它的所有登录。
通过配置预置的客户端也应使用同样强的密钥。公共客户端完全没有密钥。

#### 等待期间的尝试 {#attempts-during-the-wait}

等待期间的尝试完全不评估：不检查密码，不记录审计日志。
它返回独立错误，而非密码错误，因为密码可能是正确的：

```json
{
  "errors": [{
    "message": "too many failed sign-in attempts; try again in 8 seconds",
    "path": ["login"],
    "extensions": { "code": "THROTTLED", "retryAfterSeconds": 8 }
  }]
}
```

如果服务无法访问保留计数的存储，会完全拒绝检查密码，而不是不计数地检查。
此时 `login` 错误携带 `extensions.code: UNAVAILABLE`。
应把它视为服务中断，而非凭据被拒绝。OAuth 令牌端点不使用该存储，所以客户端认证仍工作。

#### 尝试存储已满时 {#when-the-attempt-store-is-full}

存储大小固定，每个被尝试的地址占用一个位置 10 分钟，无论账户是否存在。
针对足够多不同地址发送登录请求的人可以填满它。

存储已满时，登录仍可使用。密码仍正常检查并返回结果，但不记录新的失败，
所以尚未等待的地址不会被减速，直到旧条目过期。
已经等待的地址仍等待，但最多到当前等待结束，即最多 5 分钟。
此后它的失败也不再计数，所以存储满期间被攻击的账户不受退避保护。

这是有意的：如果改为拒绝所有登录，任何能填满存储的人都能把实例所有用户挡在外面。
猜测仍受到每请求字段上限和每次密码检查成本的限制。

这样检查的每次尝试都计入 `devicechain_usermanagement_credential_checks_total`，
标记 `outcome="store_full"`。启用 chart 告警规则时，只要出现这种情况，
`CredentialAttemptStoreFull` 告警就会触发。持续期间 user-management 日志每分钟最多记录一次警告。

告警触发时，很可能有人正在尝试许多地址：

1. 找到登录流量来源，在上游阻止它。
2. 如果流量合法，提高 `instance.config.infrastructure.nats.kvStateMaxBytes`。
   此大小适用于每个状态桶，因此确认 JetStream 卷有足够空间容纳增加的容量。

`SECRET_RESUPPLY_REQUIRED` 表示更新会改变已存储凭据的目标或发送方式。使用 `updateConnector`、`updateNotificationChannel` 或 `updateAiProvider` 时，请在同一请求中重新发送 `secret`，或使用 `secret: null` 删除凭据。若连接器回滚的目标不同，请改用 `updateConnector` 并提供目标配置和凭据。

## 批量变更就绪检查 {#fleet-operation-readiness}

从 v1.10 起，设备群操作称为**批量变更**。
请使用 `bulkChangeReadiness: BulkChangeReadiness!` 和 `BulkChangeEnforcement`。
已弃用的 `fleetOperationReadiness` 字段及其 `FleetOperationReadiness` /
`FleetOperationEnforcement` 类型仍可供 v1.9 客户端使用。
`dcctl fleet-op readiness` 也仍可使用，并向 stderr 输出一行弃用提示。

device-management 租户数据平面提供 `bulkChangeReadiness` 查询，需要
`fleet:operate` 权限；具有受限范围的成员无法使用。查询返回构建遵循的写入协议版本、
数据库当前的强制执行状态、可执行的操作类型，以及调用者租户中设备属性和代际孤立行的
实时计数（包括软删除属性）。在 v1.9 中，状态为 `NOT_INSTALLED`，且没有可执行类型；
这是安装强制执行机制的版本发布之前的预期结果；该版本即 v1.10，实例升级完成后状态即为 `ENFORCED`。目录读取失败时返回 `UNREADABLE`，
并保留其余信息。只有启用 `ALWAYS` 的触发器才算 `ENFORCED`；普通启用、仅副本启用和
禁用状态均返回 `DISABLED`。缺少或不匹配的强制执行机制返回 `NOT_INSTALLED`。
该查询会统计行数，因此应将其视为需要答案时才运行的诊断，而不是用于轮询。就绪检查在 v1.9 进入预览阶段，自 v1.11 起受兼容性保障。

查看 `executableKinds` 可了解哪些操作可用。`startBulkChange` 和 `resumeBulkChange` 使用相同的检查。

- `config.set`、`facets.set` 和 `devices.setEnabled` 要求强制执行状态为 `ENFORCED`，且孤立行计数为零。
- 即使不满足这些条件，`commands.send` 和 `ota.assign` 仍可能出现在列表中。它们分别取决于执行操作的服务是否可用。

最初的批量变更查询和变更操作（包括 `planBulkChange`、`createBulkChange` 和 `startBulkChange`）自 v1.12 起受兼容性保障。
参见[设备批量变更](../guides/bulk-changes.md)。

就绪检查命令显示这些信息，仅在状态为 `ENFORCED` 且孤立行数为零时成功退出。
v1.9 中非零退出码是预期行为。登录及实例选项与 `dcctl attr` 相同。运行示例前，请将 `DC_PASSWORD` 设为你的登录密码。

```bash
dcctl bulk-change readiness --tenant acme --email ops@example.com --password "$DC_PASSWORD" -o json
```

## 设备群目标快照 {#fleet-target-snapshots}

自 v1.13 起受兼容性保障。设备群目标快照是某个设备组中设备的冻结列表。即使源设备组之后发生变化，快照也会保留它所捕获的设备身份。
可读取整个租户的读取方看到的是已存储的列表；带范围的读取方只会看到该列表中仍然存在、
且当前在其范围内可读的设备。device-management 租户数据平面为它提供三个操作，
每个操作都需要 `device:read`：

- `createFleetTargetSnapshot` 读取组，并在所有设备都已保存后返回，因此它返回的快照始终是完整的。
  动态组从已发布的版本读取（当前生效的版本，或 `groupVersion` 指定的版本），绝不从可编辑的草稿读取；
  静态组从其当前成员读取。
- `fleetTargetSnapshot` 按令牌返回一个快照；租户没有使用该令牌的有效快照时返回 null。
- `fleetTargetSnapshotMembers` 按固定顺序分页返回设备。请将 `first` 设为 1 到 5000 之间的整数，将上一页的 `nextCursor` 作为 `after` 传入。
  如果你能读取整个租户，每台已保存的设备恰好出现一次。如果你的访问范围受限，每次翻页时可见的设备都可能变化。

快照包含什么以及保留多久：

- **每台设备都与其 id、版本标记（incarnation）和令牌一起保存。** 仅凭令牌无法标识一台设备：之后以已删除设备的令牌
  注册的设备具有不同的 id 和版本标记（incarnation），它不是快照中的那台设备。
- **设备是读取组期间位于组中的设备。** 在整个读取过程中一直位于组中的设备恰好保存一次。
  在读取组期间加入或离开的设备可能被包含，也可能不被包含，此后没有任何操作会改变快照。
- **快照绝不会被截短。** 设备超过 100,000 台的组会以 `TARGET_TOO_LARGE` 被拒绝，并且不保留任何内容。
- **快照在创建 24 小时后过期**，并在不久后被删除。一个租户最多持有 16 个有效快照；再多一个会以
  `QUOTA_EXCEEDED` 被拒绝。

只有创建过程中途停止的快照（例如请求被中断），其 `complete` 才为 false。它的设备会以
`SNAPSHOT_INCOMPLETE` 被拒绝，而不会被当作整个组返回。使用相同的 `token` 以及相同的组和版本再次调用
`createFleetTargetSnapshot` 即可完成它；对已完整的快照执行相同调用会原样返回该快照，而在该令牌下使用
其他组或版本则是 `CONFLICT`。

具有受限范围的成员只能创建和读取其访问权限所指定组的快照。无论创建快照时它能读取什么，它得到的都只是
当前可以读取的设备，`deviceCount` 统计的也是这些设备。快照由个人使用自己的访问令牌创建：
代理或服务身份可以读取快照，但不能创建快照（`AGENT_NOT_PERMITTED`）。

通过 `bulkChangeSnapshotCapabilities` 发现快照能力的功能自 v1.18 起受兼容性保障。针对快照执行 `config.set` 批量变更仍是需要显式启用的预览功能。创建、启动或恢复变更前，请检查 `startActivated`。命令批次和更新发布不能以快照为目标。

## 设备群状态汇总 {#fleet-state-summaries}

自 v1.14 起受兼容性保障。`fleetStateSummary` 按一个维度统计某个目标中的设备，让你在变更一批设备之前和之后
都能看到它们的状况。它由 device-management 租户数据平面提供，需要 `device:read`，并且不写入任何内容。

目标必须恰好是以下之一：

- `snapshotToken`：一个完整的[设备群目标快照](#fleet-target-snapshots)中冻结的设备。
- `groupToken`：某个设备组当前包含的设备。动态组从其当前生效的已发布版本读取，或从 `groupVersion`
  指定的版本读取；静态组从其当前成员读取。设备超过 100,000 台的组会以 `TARGET_TOO_LARGE` 被拒绝。

`groupBy` 选择维度：

- `DEVICE_TYPE` 按每台设备的类型令牌统计。
- `CONFIG_SYNC` 按每台设备最近一次上报的配置与**当前期望**的配置（即它最新的配置修订）的比较结果统计：

  | 值 | 设备 |
  | --- | --- |
  | `IN_SYNC` | 已针对当前修订及其摘要上报 `APPLIED` |
  | `PENDING` | 已上报过，但不是对当前修订的结论：上报针对的是较旧的修订、内容为 `RECEIVED`，或携带的是其他摘要 |
  | `REJECTED` | 已针对当前修订及其摘要上报 `REJECTED` |
  | `NEVER_REPORTED` | 有期望的修订，但从未对任何修订上报 |
  | `NOT_CONFIGURED` | 没有任何配置修订，因此对它没有任何期望 |

  一旦期望的是修订 2，已应用修订 1 的设备就是 `PENDING` 而不是 `IN_SYNC`，即使它最近一次上报仍然是
  `APPLIED`。拒绝了较旧修订的设备同样是 `PENDING`：它对当前修订还没有任何表态。

如何解读结果：

- **`buckets` 最多包含 `first` 个值**（默认 50，最多 200），按数量从大到小排列。没有任何设备具有的值不会列出。
- **数量上限不会丢弃任何设备。** 超出 `first` 的所有值对应的设备会合计到 `otherCount`，并且
  `truncatedBuckets` 为 true。各分组的数量加上 `otherCount` 始终等于 `deviceCount`。
- **空目标不是错误。** 它返回 `deviceCount` 0，且没有分组。
- **只统计你可以读取的设备。** 具有受限范围的成员只能指定其访问权限所指定的组，或由这样的组创建的快照，
  并且只统计它当前可以读取的设备。快照中此后已被删除的设备不计入，之后以其令牌注册的设备也不计入。
- **统计不是在同一时刻完成的。** 设备分批读取；每台设备只统计一次，取其所在批次被读取时的状态。
  `asOf` 是统计开始的时间。

目标很大时会读取其中的每一台设备。请在需要结果时调用它，不要轮询。

`dcctl bulk-change state` 通过 `--snapshot` 或 `--group` 读取同一份汇总，并使用 `--by config-sync`（默认）
或 `--by device-type`。请将 `DC_PASSWORD` 设为你的登录密码。

```bash
dcctl bulk-change state --snapshot nightly-fleet --tenant acme --email ops@example.com --password "$DC_PASSWORD"
dcctl bulk-change state --group field-sensors --by device-type --first 10 -o json --tenant acme --email ops@example.com --password "$DC_PASSWORD"
```

表格列出每个值及其设备数量；当 `--first` 省略了部分值时，还会有一行 `(other values)` 包含其余设备。
被拒绝时命令以非零状态退出，并把服务器的代码放在最前面，例如 `SNAPSHOT_NOT_FOUND`、
`SNAPSHOT_INCOMPLETE`、`GROUP_NOT_FOUND` 或 `TARGET_TOO_LARGE`。

## 设备群最新读数 {#fleet-latest-readings}

在 device-state 端点上，使用 `state:read` 和 `device:read` 调用 `fleetLatestMeasurement(target, name, maxAgeSeconds)`。只指定一个设备组、设备类型或客户，提供确切的测量名称和以秒为单位的正数最大时长。结果包含汇总统计量、计算时间，以及调用者可见设备中有贡献、过期和缺失的读数计数。没有读数参与计算时，计数为零，总和、平均值、最小值和最大值均为空。

每次调用都会验证成员。可见设备超过 20,000 台、单位不一致或未知，或者成员无法验证时，请求会被拒绝。同一租户同一时间只能运行一次汇总。使用架构中记录的 `extensions.code` 处理拒绝。在滚动升级期间，旧版 device-state Pod 可能拒绝此字段。

例如，可以读取一个设备组的总功率，并检查有多少条读数参与了计算。

```graphql
# schema: device-state
query FleetPower($group: String!) {
  fleetLatestMeasurement(target: { groupToken: $group }, name: "power", maxAgeSeconds: 60) {
    sum
    unit
    asOf
    coverage { visibleMembers contributing stale missing }
  }
}
```
