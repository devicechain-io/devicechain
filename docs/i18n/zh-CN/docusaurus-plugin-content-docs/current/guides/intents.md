---
title: 读取和更改意图
---

# 读取和更改意图

**Preview.** 使用 `dcctl intent list`、`get TOKEN` 和 `versions TOKEN` 读取意图，使用 `create`、`edit`、`publish`、`rollback`、`suspend`、`resume` 和 `retire` 更改意图。意图通过 GraphQL 和 `dcctl` 管理，仅限命令行（command line only）。这些命令需要启用自动化区域。此版本中的意图只观察并报告将会进行的更改，不会操作设备。

## 访问权限 {#access}

使用 `--tenant`、`--email` 和 `--password`，以具有 `intent:read`（读取）或 `intent:write`（更改）权限的租户成员身份登录；需要第二因素时添加 `--otp`。仅限租户部分范围的成员和服务令牌会被拒绝。通过 `--server` 和 `--tls` 选择主机，或使用 `--instance` 读取声明的主机与 TLS 设置。服务器的拒绝消息和代码会原样保留。

## 读取命令 {#read-commands}

`list` 按从新到旧的顺序读取所有分页。可选的 `--lifecycle` 接受 `DRAFT`、`SHADOW`、`ACTIVE`、`SUSPENDED` 或 `RETIRED`。`get` 包含草稿规格和服务器的草稿摘要。`versions` 按从新到旧的顺序读取所有已发布版本分页，包括规格、摘要、编译器构建和发布者。使用 `-o table`（默认）或 `-o json`。

运行以下示例前，在本地设置 `PASSWORD`：

```bash
dcctl intent list --lifecycle SHADOW --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
dcctl intent get harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD" -o json
dcctl intent versions harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
```

JSON 列表包含 `results`、`totalRecords` 和 `countBasis`；`get` 返回单个意图对象。只有全部分页成功后才打印列表。`this instance does not serve intents` 表示连续的发现样本均未找到自动化路由或所需字段；消息会区分这两种情况。`still upgrading; retry` 表示支持情况混合或未知：请等待后重试。即使旧 Pod 随后响应，也会保留之前的支持证据。这些情况不会被显示为令牌缺失或零结果。实际的 `NOT_FOUND` 拒绝会原样保留。


## 更改命令 {#change-commands}

更改意图需要 `intent:write`。仅限租户部分范围的成员、代理和服务令牌会被拒绝。`publish` 和 `rollback` 还需要 `device:read`；`suspend` 也可以使用 `alarm:write` 代替 `intent:write`。每个命令只发送一次更改，并按服务器返回的内容打印意图，可使用 `-o table`（默认）或 `-o json`。

`create -f FILE` 和 `edit TOKEN -f FILE` 读取 YAML 或 JSON 格式的意图文件：

```yaml
apiVersion: automation.devicechain.io/v1alpha1
kind: Intent
metadata:
  token: harbor-mode
  name: Harbor mode
  description: Quay lamps hold eco mode
spec:
  target:
    groupToken: quay-lamps
    groupVersion: 3
  point:
    configKey: mode
  value:
    valueType: STRING
    value: eco
  class: OPTIMIZATION
  ceiling:
    maxDevices: 100
  reconcile:
    minIntervalSeconds: 300
    maxLinesPerReconcile: 50
    maxActuationsPerDevicePerDay: 4
```

文件按严格模式读取。未知键、缺失键、重复键、第二个文档、其他 `apiVersion` 或 `kind`，以及平台拒绝的规格，都会在发送任何内容之前被拒绝。`create` 创建一个归你所有的 `DRAFT` 意图。`edit` 只替换草稿规格：它先读取意图，并提交所读到的草稿摘要，因此如果草稿在此期间发生变化，服务器会返回 `CONFLICT`。命令会打印该结果且不会重试；请重新读取意图后再决定。令牌、名称或描述与意图不一致的文件会被拒绝。

`publish TOKEN` 将草稿发布为新版本，并使意图进入 `SHADOW`。添加 `--draft-digest` 并传入 `get`、`create` 或 `edit` 打印的摘要，即可只发布你读到的那份草稿；不加该标志时，命令会读取意图并发布当时保存的草稿。`rollback TOKEN --version N` 将较早的版本作为下一个版本重新发布。`suspend TOKEN` 停止 `SHADOW` 意图，并可用 `--note` 记录备注；`resume TOKEN` 使其回到 `SHADOW`；`retire TOKEN` 将其永久终止：没有删除操作，已退役的令牌在该租户中不会再被使用。

```bash
dcctl intent create -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent edit harbor-mode -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent publish harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent rollback harbor-mode --version 1 --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent suspend harbor-mode --note "maintenance window" --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent resume harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent retire harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
```

拒绝会连同服务器的代码和消息原样打印，且不会重试，例如 `CONFLICT`、`INVALID_SPEC`、`NOT_IN_STATE`、`OVERLAPPING_INTENT`、`QUOTA_EXCEEDED` 或 `BOUNDARY_NOT_HELD`。只要实例无法检查意图的目标，`publish` 和 `rollback` 就会以 `DEPENDENCY_UNAVAILABLE` 被拒绝；此时不会发布任何内容。

## 预览文档 {#preview-a-document}

GraphQL 查询 `previewIntent` 接收一份意图文档，并答复其目标当前的情况：目标中有多少设备、这些设备按其配置文件为该键声明的值类型的分布，以及有多少设备持有值。配置文件未声明该键的设备计入 `declaredValueType` 为空的一行。它不存储任何内容，并且需要同时具备 `intent:write` 和 `device:read`；代理、服务令牌以及仅限租户部分范围的成员会被拒绝。

它的 `eligibility` 为 `ELIGIBLE`，或者发布时针对目标、声明或与其他意图的重叠会给出的拒绝代码。符合条件并不表示该文档一定会发布：该答复是一个快照，而且发布时还会检查租户的被观察设备配额，预览不读取该配额，因此发布仍可能被拒绝。每个租户同一时间只运行一个预览；第二个会以 `CONFLICT` 拒绝，可以重试。答复中的每个计数都来自期望记录。

```bash
dcctl intent preview -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent preview -f harbor-mode.yaml --token harbor-mode -o json --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
```

`dcctl intent preview -f FILE` 像 `create` 一样严格读取意图文件，并在登录之前完成读取，只发送其中的 spec。当文件是某个已存在意图的草稿时，添加 `--token`，这样该意图自己已发布的版本就不会被算作重叠。表格形式按声明的值类型列出成员，配置文件未声明该键的成员显示在 `not declared` 行。目标无法被观察时，每个计数和声明都显示为 `unknown`，绝不会显示为 0，`-o json` 则输出 `null`。结论以“符合发布条件”的形式输出，而不是发布一定会成功的承诺。不符合条件的文档是一种答复，会连同其代码一起输出，命令正常退出。

## 数字的含义 {#what-the-numbers-mean}

**期望记录**是 DeviceChain 为每台设备保存的配置，而非设备报告的状态。将来的 `drifted: 0` 表示该记录符合意图，并不证明设备已应用配置。这些读取命令不提供设备偏差计数。列表总数统计意图或版本记录，版本号和 epoch 用于标识修订。带有总数的表格末尾显示 `Counts are from the desired record, not from device reports.` JSON 列表在顶层包含 `"countBasis": "desired-record"`。

参阅[命令参考](../reference/dcctl.md#dcctl-intent)和 [Preview 策略](../deployment/versioning-policy.md#compatibility-surfaces)。
