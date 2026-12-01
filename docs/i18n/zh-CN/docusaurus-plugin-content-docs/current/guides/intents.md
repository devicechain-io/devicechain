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

## 预览文档 {#preview-a-document}

GraphQL 查询 `previewIntent` 接收一份意图文档，并答复其目标当前的情况：目标中有多少设备、这些设备按其配置文件为该键声明的值类型的分布，以及有多少设备持有值。配置文件未声明该键的设备计入 `declaredValueType` 为空的一行。它仅通过 GraphQL 提供，不存储任何内容，并且需要同时具备 `intent:write` 和 `device:read`；代理、服务令牌以及仅限租户部分范围的成员会被拒绝。

它的 `eligibility` 为 `ELIGIBLE`，或者发布时针对目标、声明或与其他意图的重叠会给出的拒绝代码。符合条件并不表示该文档一定会发布：该答复是一个快照，而且发布时还会检查租户的被观察设备配额，预览不读取该配额，因此发布仍可能被拒绝。每个租户同一时间只运行一个预览；第二个会以 `CONFLICT` 拒绝，可以重试。答复中的每个计数都来自期望记录。

## 数字的含义 {#what-the-numbers-mean}

**期望记录**是 DeviceChain 为每台设备保存的配置，而非设备报告的状态。将来的 `drifted: 0` 表示该记录符合意图，并不证明设备已应用配置。这些读取命令不提供设备偏差计数。列表总数统计意图或版本记录，版本号和 epoch 用于标识修订。带有总数的表格末尾显示 `Counts are from the desired record, not from device reports.` JSON 列表在顶层包含 `"countBasis": "desired-record"`。

参阅[命令参考](../reference/dcctl.md#dcctl-intent)和 [Preview 策略](../deployment/versioning-policy.md#compatibility-surfaces)。
