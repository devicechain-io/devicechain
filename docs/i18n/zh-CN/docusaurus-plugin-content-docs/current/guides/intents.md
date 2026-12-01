---
title: 读取意图
---

# 读取意图

**Preview.** 使用 `dcctl intent list`、`get TOKEN` 和 `versions TOKEN` 读取意图。意图通过 GraphQL 和 `dcctl` 管理，仅限命令行（command line only）。这些命令读取现有意图，需要启用自动化区域。此版本中的意图只观察并报告将会进行的更改，不会操作设备。

## 访问权限 {#access}

使用 `--tenant`、`--email` 和 `--password`，以具有 `intent:read` 权限的租户成员身份登录；需要第二因素时添加 `--otp`。仅限租户部分范围的成员和服务令牌会被拒绝。通过 `--server` 和 `--tls` 选择主机，或使用 `--instance` 读取声明的主机与 TLS 设置。服务器的拒绝消息和代码会原样保留。

## 读取命令 {#read-commands}

`list` 按从新到旧的顺序读取所有分页。可选的 `--lifecycle` 接受 `DRAFT`、`SHADOW`、`ACTIVE`、`SUSPENDED` 或 `RETIRED`。`get` 包含草稿规格和服务器的草稿摘要。`versions` 按从新到旧的顺序读取所有已发布版本分页，包括规格、摘要、编译器构建和发布者。使用 `-o table`（默认）或 `-o json`。

运行以下示例前，在本地设置 `PASSWORD`：

```bash
dcctl intent list --lifecycle SHADOW --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
dcctl intent get harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD" -o json
dcctl intent versions harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
```

JSON 列表包含 `results`、`totalRecords` 和 `countBasis`；`get` 返回单个意图对象。只有全部分页成功后才打印列表。`this instance does not serve intents` 表示连续的发现样本均未找到自动化路由或所需字段；消息会区分这两种情况。`still upgrading; retry` 表示支持情况混合或未知：请等待后重试。即使旧 Pod 随后响应，也会保留之前的支持证据。这些情况不会被显示为令牌缺失或零结果。实际的 `NOT_FOUND` 拒绝会原样保留。

## 数字的含义 {#what-the-numbers-mean}

**期望记录**是 DeviceChain 为每台设备保存的配置，而非设备报告的状态。将来的 `drifted: 0` 表示该记录符合意图，并不证明设备已应用配置。这些读取命令不提供设备偏差计数。列表总数统计意图或版本记录，版本号和 epoch 用于标识修订。带有总数的表格末尾显示 `Counts are from the desired record, not from device reports.` JSON 列表在顶层包含 `"countBasis": "desired-record"`。

## 通过 GraphQL 编写和发布 {#author-and-publish}

意图通过自动化区域的 GraphQL 端点 `/api/automation/graphql` 编写，须以已登录的人员身份进行：所有变更都会拒绝代理或服务令牌（`AGENT_NOT_PERMITTED`），也会拒绝仅限于租户部分范围的成员。`createIntent` 需要 `intent:write`；`publishIntent` 和 `rollbackIntent` 还需要 `device:read`。规格是一个以字符串形式传入的 JSON 文档。下面这个示例要求已发布动态组 `quay-lamps` 第 3 版中的设备持有配置值 `dim` = `40`：

```json
{
  "target": { "groupToken": "quay-lamps", "groupVersion": 3 },
  "point": { "configKey": "dim" },
  "value": { "valueType": "LONG", "value": "40" },
  "class": "SCHEDULE",
  "ceiling": { "maxDevices": 2000 },
  "reconcile": {
    "minIntervalSeconds": 60,
    "maxLinesPerReconcile": 500,
    "maxActuationsPerDevicePerDay": 4
  }
}
```

```graphql
mutation Create($request: IntentCreateRequest!) {
  createIntent(request: $request) { token lifecycle draftDigest }
}

mutation Publish($token: String!, $digest: String!) {
  publishIntent(token: $token, draftDigest: $digest) { token lifecycle publishedVersion }
}
```

把规格文档作为字符串 `request.spec` 传入，并附上 `token`、`name` 以及可选的 `description`。`createIntent` 返回一个 `DRAFT`；它的 `draftDigest` 就是 `publishIntent` 必须指明的摘要，因此在你读取之后被改动过的草稿会以 `CONFLICT` 被拒绝，而不会在你不知情的情况下发布。用 `replaceIntentDraft` 修改草稿，并在 `expectedDraftDigest` 中给出你最后读到的摘要。值文本必须精确：请按 device-management 存储该值的写法书写，因为比较时按原样进行。`target.groupVersion` 指向该组的某个已发布版本，组成员在该版本处冻结。

发布会生成新版本并使意图进入 `SHADOW`。再次发布相同的规格不会有任何变化。`rollbackIntent` 把较早的版本作为下一个版本再次发布，且只能从 `SHADOW` 执行。`suspendIntent`（也可用 `alarm:write` 执行）、`resumeIntent` 和 `retireIntent` 用于推进生命周期；已退役意图的令牌永远不会被重用。如上所述，可以用 `dcctl intent get` 读回结果。

## 重叠 {#overlaps}

两个有效的意图不能对有共同设备的同一类别持有同一个配置键。`publishIntent` 会询问 device-management，当同一键和类别上的另一个有效意图与目标共享设备时，以 `OVERLAPPING_INTENT` 拒绝，并在 `otherIntentToken` 扩展中指出另一个意图。解决办法是缩小其中一个组、改用另一个键或类别，或退役另一个意图，然后重新发布。`CANDIDATE_TARGET_REJECTED` 表示因为某个目标被拒绝而无法判定二者是否重叠；必须先修改另一个意图或其组，重试无济于事。

## 故障排查 {#troubleshooting}

| 拒绝码 | 含义与处理 |
| --- | --- |
| `INVALID_SPEC` | 规格无法解析或未通过校验：未知或重复的键、缺失的字段、非整数的数字，或超出限制的值。请与 `automationInfo` 报告的限制对照。 |
| `CONFLICT` | 草稿在你读取之后被改动，租户中另一次发布占用了名额，或该令牌曾被使用过。请重新读取该意图后重试。 |
| `NOT_IN_STATE` | 当前生命周期不允许该操作，例如对 `DRAFT` 执行 `rollbackIntent`。 |
| `TARGET_REJECTED`、`KEY_UNDECLARED`、`DECLARED_TYPE_MISMATCH`、`CEILING_EXCEEDED` | 无法观察目标：该组或版本不可用，没有任何成员的配置档案声明该键，没有任何成员以预期值的类型声明它，或该组成员数超过 `ceiling.maxDevices`。 |
| `QUOTA_EXCEEDED` | 租户已达到未退役意图数量的上限，或其意图共同观察的设备数上限；`quota` 扩展会指明是哪一个。 |
| `DEPENDENCY_UNAVAILABLE` | device-management 没有给出可用的答复，或发布截止时间已到。没有写入任何内容。升级期间，请在升级完成后重新发布。 |
| `BOUNDARY_NOT_HELD` | 该区域无法证明消息代理会拒绝匿名客户端。在能够证明之前，除 `suspendIntent` 和 `retireIntent` 外的所有变更都会被拒绝。 |
| `AGENT_NOT_PERMITTED` | 代理或服务令牌试图更改意图。请以人员身份登录。 |

到达 `SHADOW` 的意图在此版本中不会对设备执行操作，`lifecycle` 也不会变为 `ACTIVE`。


参阅[命令参考](../reference/dcctl.md#dcctl-intent)和 [Preview 策略](../deployment/versioning-policy.md#compatibility-surfaces)。
