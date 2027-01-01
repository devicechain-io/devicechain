---
title: 为什么我的设备数据没有出现
---

# 为什么我的设备数据没有出现 {#why}

设备在发送事件，却什么也没有出现。在翻阅 Pod 日志之前，先看看平台**拒绝**了什么。平台在拒绝一个事件或无法存储它时，会留下一条简短记录，你的租户可以读取这些记录。

控制台中对应这些记录的页面在[摄取失败](../user-guide/ingest-failures.md)中介绍。

:::note 状态
已提供。在控制台的 **Monitor** 部分打开**数据接收失败（Ingest failures）**，或在 event-management 的 GraphQL API 上查询 `failedEvents` 和 `failedEventSummary`。两者都需要 `device:write`（管理设备、因而能对拒绝采取行动的成员所持有的授权），而不是每个成员都拥有的只读基线；也不向访问范围仅限于部分客户的成员提供：被拒绝的事件常常指向一个并不存在的设备，因此不属于任何客户。
:::

## 你看到的是什么 {#what}

每一行是一个被拒绝的事件，按时间从新到旧：

| 列 | 含义 |
| --- | --- |
| **记录时间** | 平台记录该拒绝的时间，使用平台的时钟，而不是设备的时钟。 |
| **原因** | 为什么被拒绝，见下表。 |
| **设备 ID** | **发送方声称**的 ID。它只是发送方的说法，并不证明该设备存在：对于未知设备，它在你的注册表中不对应任何东西。 |
| **平台的说明** | 平台自己的措辞，最长 512 字节。 |
| **另并入** | 同一设备、同一原因的更多记录被并入本行计数的数量，见[洪泛上限](#flood-bound)。 |

报告中的事件**不会自动重试**。请先排除故障。如果运维人员已启用[失败事件重放](../user-guide/ingest-failures.md#replay)（预览），你可以先选择 **Preview**（预览）检查事件，再选择 **Replay**（重放），将符合条件的事件写入历史记录一次。重放不会触发告警、发送命令或改变最后已知状态。

## 原因与处理 {#reasons}

| 原因 | 发生了什么 | 检查什么 |
| --- | --- | --- |
| **未知设备**（`DEVICE_NOT_FOUND`） | 没有设备具有发送方给出的令牌。 | 注册该设备，或更正它发送的令牌。令牌不是设备的名称，也不是它的凭据，参见[三种标识符](./connecting-a-device.md#three-identifiers)。 |
| **凭据被拒绝**（`UNAUTHENTICATED`） | 设备出示的凭据缺失或错误。 | 设备的[凭据](./device-credentials.md)：是否已轮换、过期，或从未配置到设备上？ |
| **不是此网关的设备**（`NOT_GATEWAY_CHILD`） | 网关为一个未分配给它、或不存在的设备发布了事件。 | 设备的[网关分配](./connecting-a-device.md)。 |
| **无效消息**（`INVALID`） | 消息无法读取，或其中的某个值被拒绝（不是数字、超出指标范围、早于 366 天前或被解码器拒绝）。记录的错误文本会说明具体原因。 | 根据错误检查载荷格式、指标定义、事件时间和解码器。 |
| **平台错误**（`API_CALL_FAILED`） | 事件所需的某个平台服务无法访问，或存储事件失败。 | 无法从设备一侧解决。请告知你的运维人员；细节在平台日志中，不会向你显示。 |
| **集成别名已变更**（`INTEGRATION_ALIAS_MISMATCH`） | 某个集成的事件指向的设备，已不再持有匹配它时所用的别名。 | 设备在[集成](./inbound-integrations.md)中的别名。 |
| **其他原因**（`UNKNOWN`） | 当前版本未命名的原因。 | 该行带有原因代码，绝不会显示为其他原因。 |

如果表为空而数据仍然缺失，说明平台没有记录任何拒绝：请检查设备是否[已禁用](./device-credentials.md#disabling-a-device)（已禁用设备的事件会被丢弃并计数，不会列在这里）、设备的连接、它的[实时状态](../user-guide/devices.md)，以及事件是否到达了代理。

## 在设备页面上 {#device-page}

如果你知道是哪台设备没有数据，请从这里开始：设备**概览**中的[此设备为什么没有上报？](../user-guide/devices.md#device-silence)会检查读数经过的路径，并指出第一个问题。

如果某设备的事件在过去 24 小时内被拒绝，其详情页会提示，并附带指向该设备拒绝原因的链接。

## 通过命令行 {#cli}

`dcctl events failed` 以租户成员的身份读取相同的记录，同样需要 `device:write`：

```bash
# 过去一天的失败，按原因计数，并列出造成其中大部分的设备
dcctl events failed -s dc.example.com --tls --tenant acme --email ops@acme.example --password "$PASSWORD" --summary

# 某台设备因某个原因被拒绝的记录，按时间从新到旧，以 JSON 输出
dcctl events failed --tenant acme --email ops@acme.example --password "$PASSWORD" \
  --device sensor-17 --reason device-not-found --since 6h --output json
```

`--since` 和 `--until` 接受 RFC 3339 时间，或距今多长时间（`6h`）。平台最多向前读取 31 天。列表在 `--limit` 条记录（默认 100）处停止，并在仍有更多匹配记录时说明。`--summary` 只接受 `--since`（默认 24 小时）。参见[命令参考](../reference/dcctl.md#dcctl-events-failed)。该命令不会返回原始事件。

使用 `dcctl events failed --provenance` 查看已记录的主体类型和目标设备。滚动升级前或升级期间记录的失败事件可能缺少来源信息。这些记录显示为 `unknown`（未知），始终不符合重放条件。

## 洪泛上限 {#flood-bound}

只要整个设备群中有一个凭据错误，每秒就可能有成千上万个事件被拒绝。如果全部保存，列表和它背后的存储都会失去用处。因此：

- 每个设备、每种原因每小时最多保留 **10 条记录**；更多的记录被**计数**到其中最新的一条上（**另并入**列）；
- 每种原因跨所有设备每小时最多逐条列出 **1,000 条记录**。用捏造的令牌探测同样受此限制；其余记录并入一条标明“该原因的更多记录”的行。

计数不会遗漏任何记录：原因标签上的总数包含所有被并入的记录。计数衡量的是量级，而不是审计：计数大约每秒写入一次，因此在数据库故障期间它们暂存于内存中，故障排除前重启平台会丢失这些计数。

## 保留多久 {#retention}

默认七天。运维人员通过 event-management 配置中的 `lifecycle.failedEventRetentionDays` 修改（`0` 表示无限期保留）；它独立于管理遥测数据的 `lifecycle.retentionDays`。

对于平台归档了原始事件的情况，原始事件只会在平台失败流中保留到该流的大小上限将其滚动淘汰为止。原始事件已被淘汰的记录仍会列出，并说明原始事件已不再保留（API 中为 `payloadStatus: EXPIRED`）。这不是错误。有些记录从未有过原始事件：平台完全无法读取某条消息时，不会保留其任何内容，控制台会显示“未保留原始事件”（`payloadStatus: NOT_RETAINED`）。API 不会返回原始事件本身。

## 删除租户 {#deletion}

这些记录随租户的其余数据一起被擦除。已删除的租户不会留下任何记录。

## 面向运维人员 {#operators}

当同一原因的拒绝速率持续 15 分钟超过每秒一条记录时，会触发 `FailedEventsSustained`。其依据的序列统计每一条记录，包括被洪泛上限并入的记录。参见[可观测性](../deployment/observability.md)和[指标参考](../deployment/metrics-reference.md#event-management)。
