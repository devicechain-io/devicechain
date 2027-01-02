---
title: 读取和更改意图
---

import GuideShot from '@site/src/components/GuideShot';

# 读取和更改意图

使用 `dcctl intent list`、`get TOKEN` 和 `versions TOKEN` 读取意图，使用 `create`、`edit`、`publish`、`rollback`、`suspend`、`resume` 和 `retire` 更改意图。配置意图通过 GraphQL 和 `dcctl` 管理，仅限命令行（command line only）。结果意图（预览版）在控制台中有自己的页面：**运维 > 结果意图**。结果意图的试运行只计入设备以自身身份发送的读数，即设备使用自己的登录信息、证书或凭据登录平台后发送的读数；通过网关、集成、Sparkplug 或 LwM2M 到达的读数不计入，更换设备的物理单元之后，通过普通 MQTT 登录发送的读数也不计入。这些命令需要启用自动化区域。意图会观察并报告将会进行的更改。一项默认关闭的预览功能允许租户管理员让[一个已批准的意图执行](#acting-intents)。已发布的意图会被评估，其将会进行的更改以[状态、计划和影子报告](#shadow-evaluation)的形式提供。要运行它们所在的区域，参见[运行自动化区域](../deployment/automation-area.md)。

<GuideShot id="outcome-intent-trial" alt="结果意图 ahu-201-supply-air 的页面，标记为试运行且不改变任何内容。当前状态列出在请求审核之前还缺少什么。它可以做什么说明送风温度的目标范围、它会修改的设定值及其限制。试运行部分显示有多少分钟具有可用读数，以及平台做出了什么决定和原因。" />

## 意图是什么，不是什么 {#what-an-intent-is}

意图声明一个已发布动态设备组的设备应当保持的配置值，例如组 `quay-lamps` 的版本 3 中 `mode` = `eco`。它与规格、已发布版本以及谁更改过它的记录一起存储。

意图：

- 在发布时接受检查，对象是目标设备组，以及同一键和类别上的所有其他有效意图；
- 发布后在 `SHADOW` 状态下接受评估：自动化区域读取其目标，并记录该意图将会进行的更改，但不会执行这些更改；
- 不会写入设备，除非租户管理员在[可执行意图](#acting-intents)预览功能下启动它；`automationInfo` 报告 `activationServed: true`，表示此版本具备该能力，并不表示有意图已获准执行；
- 由人读取和更改，绝不由代理或服务令牌读取或更改。

其目标是**期望记录**中的设备数量：即 DeviceChain 保存的配置，而不是设备上报的状态。

| 生命周期 | 含义 | 如何进入 |
| --- | --- | --- |
| `DRAFT` | 编写中；不观察任何内容。 | `create`；`edit` 更改草稿并保持该状态。 |
| `SHADOW` | 已发布；被观察并据此报告，不执行。 | `publish`、`rollback`，或从 `SUSPENDED` 执行 `resume`。 |
| `SUSPENDED` | 由人停止，可附带说明。 | 从 `SHADOW` 执行 `suspend`。 |
| `RETIRED` | 永久结束；其令牌在租户内绝不会被重用。 | `retire`。 |
| `ACTIVE` | 保留。 | 未使用。执行中的意图仍处于 `SHADOW`；请读取 `intentExecution` 了解它是否在执行。 |

`edit` 在 `DRAFT`、`SHADOW` 和 `SUSPENDED` 中均可使用。`publish` 可从 `DRAFT` 和 `SHADOW` 执行，`rollback` 只能从 `SHADOW` 执行，两者在 `SUSPENDED` 状态下都会被拒绝并返回 `NOT_IN_STATE`：请先恢复。`retire` 可从任何尚未处于 `RETIRED` 的状态执行。

通常的流程是：`create`，反复 `edit` 直到草稿正确，`publish`，在维护窗口前后使用 `suspend` 和 `resume`，用 `rollback` 把较早的版本作为下一个版本再次发布，不再需要时 `retire`。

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


### 读取影子评估 {#read-shadow-evaluations}

使用与其他读取命令相同的租户凭据。这三个命令都支持 `-o table`（默认）和 `-o json`。

```bash
dcctl intent status harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
dcctl intent plans harbor-mode --page-number 2 --page-size 25 --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD" -o json
dcctl intent shadow-report harbor-mode --from 2026-11-01T00:00:00Z --to 2026-11-02T00:00:00Z --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
```

- `status TOKEN` 显示最近一次评估的状态、代码和时间戳，以及意图当前的纪元（epoch）。如果没有状态，表格会显示 `no status`，JSON 会返回 `"status": null` 和当前纪元。
- `plans TOKEN` 按从新到旧的顺序读取一页已记录的计划，涵盖所有已发布的版本。默认读取第 1 页，每页 100 条计划。使用 `--page-number` 和 `--page-size` 翻页或调整每页条数。输出包含本页记录的起止位置和总数。
- `shadow-report TOKEN --from TIME [--to TIME]` 汇总实际统计的时间窗口。请使用 RFC 3339 时间戳。窗口包含开始时间，不包含结束时间。省略 `--to` 时使用服务器当前时间。报告显示已记录的计划数、意图原本会创建的批量变更及其涉及的设备数、按代码统计的进入 `BLOCKED` 次数、各状态的持续时间、所有者资格变化，以及到目前为止连续处于 `SHADOW` 的时间。计数来自 DeviceChain 为每台设备保存的期望记录。遇到 `INVALID_WINDOW` 时，请检查时间戳格式和先后顺序。遇到 `WINDOW_TOO_LARGE` 时，请缩短时间窗口。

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

该文件借用了 Kubernetes 清单的结构，但它是 dcctl 的文件格式，而不是 Kubernetes 资源。dcctl 将意图发送到平台，由平台存储，因此该文件不通过 `kubectl` 应用。`apiVersion` 和 `kind` 两行标识文件格式，以便与以后的格式区分。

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

它的 `eligibility` 为 `ELIGIBLE`，或者发布时针对目标、声明或与其他意图的重叠会给出的拒绝代码。符合条件并不表示该文档一定会发布：该答复是一个快照，而且发布时还会检查租户的被观察设备配额，预览不读取该配额，因此发布仍可能被拒绝。每个 `automation` Pod 同一时间只能为同一租户运行一个预览。如果该租户的第二个预览请求到达同一个 Pod，你会收到 `CONFLICT`。请等第一个预览结束后重试。答复中的每个计数都来自期望记录。

```bash
dcctl intent preview -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent preview -f harbor-mode.yaml --token harbor-mode -o json --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
```

`dcctl intent preview -f FILE` 像 `create` 一样严格读取意图文件，并在登录之前完成读取，只发送其中的 spec。当文件是某个已存在意图的草稿时，添加 `--token`，这样该意图自己已发布的版本就不会被算作重叠。表格形式按声明的值类型列出成员，配置文件未声明该键的成员显示在 `not declared` 行。目标无法被观察时，每个计数和声明都显示为 `unknown`，绝不会显示为 0，`-o json` 则输出 `null`。结论以“符合发布条件”的形式输出，而不是发布一定会成功的承诺。不符合条件的文档是一种答复，会连同其代码一起输出，命令正常退出。

## 状态、计划和影子报告 {#shadow-evaluation}

每个自动化 Pod 每 15 秒评估一次到期的已发布意图，同时最多评估两个。评估只读取 device-management：目标的成员及其对该键持有的值、意图的所有者能否执行其将创建的批量变更，以及租户内是否可以启动批量变更。当读取的内容与上一次评估不同时，评估会记录一个**计划**：按结果统计的设备，以及该意图将创建的批量变更的规模。不会向任何设备发送内容，也不会创建任何批量变更。意图的评估频率不会高于其 `reconcile.minIntervalSeconds`，评估较慢时频率会更低。

可以通过 GraphQL 或[上面的 dcctl 命令](#read-shadow-evaluations)读取评估记录。这些读取操作要求 `intent:read` 权限。仅限租户部分范围的成员和服务令牌会被拒绝。

- `Intent.status` 是该意图如果执行操作将处于的状态：一个状态（`SATISFIED`、`CONVERGING`、`PARTIAL` 或 `BLOCKED`）、在有原因时说明原因的代码，以及该状态所依据的计划。意图处于草稿、已暂停或已退役状态时，以及从每次发布、回滚或恢复起直到此后的第一次评估完成之前，它为 null。null 绝不表示已满足。
- `intentPlans(token, criteria)` 按从新到旧的顺序列出意图在其所有已发布版本中记录的计划。超过 90 天或超出最新 5,000 条的计划会被删除，但状态所依据的那一条除外。
- `intentShadowReport(token, from, to)` 汇总以 RFC 3339 时间戳指定的时间窗口，包含 `from`、不包含 `to`（默认为当前时间）：记录的计划数、该意图将会创建的批量变更及其将包含的设备数、其状态按代码每次变为 `BLOCKED` 的次数、其保持每个状态的时长（各时长之和等于该窗口，没有状态的时间其状态为 null）、其所有者资格的每次变化，以及它已处于 `SHADOW` 的时长。它只读取已记录的内容，不向 device-management 发出任何请求。 `journalRetainedFrom` 字段给出所保留日志的起始时间。如果请求的开始时间更早，报告的窗口从该时间开始。超过 90 天的评估事件可能会被压缩。批量变更总数统计预览非空的合格计划，也包括观测结果不变但资格发生变化时产生的新计划。

```graphql
query Report($token: String!, $from: String!) {
  intent(token: $token) { lifecycle status { state code plan { memberCount driftedCount plannedLines } } }
  intentShadowReport(token: $token, from: $from) {
    journalRetainedFrom wouldBeBulkChanges wouldBeLines
    refusals { code count }
    statusTimes { state code seconds }
  }
}
```

## 数字的含义 {#what-the-numbers-mean}

**期望记录**是 DeviceChain 为每台设备保存的配置。`driftedCount` 为 0 表示该记录符合意图。`dcctl intent plans`、`dcctl intent shadow-report` 和对应的 GraphQL 评估字段中的设备计数均来自期望记录。要确认设备是否已应用配置，请查看设备报告的状态。列表总数统计的是意图、版本或计划等记录。版本号和纪元用于标识修订。`list` 和 `versions` 的 JSON 输出将 `countBasis` 标记为 `desired-record`。

## 配置计数 {#configuration-counts}

使用 `dcctl intent counts lamps` 查询意图发布时固定的设备组。添加
`--profile dock-sensor` 可仅统计观测时使用该活动配置文件的成员。使用 `-o json`
获取结构化输出。GraphQL 查询为 `intentConfigurationCounts(token: String!, profileToken: String)`。
MCP 工具 `get_intent_configuration_counts` 接受 `token` 和可选的 `profileToken`，
并使用 `intents` OAuth 作用域。三个接口都需要租户范围的 `intent:read` 和 `device:read` 权限。

期望记录计数反映当前声明和存储的期望值。上报配置计数依据设备最后一次被接受的配置报告
及其修订文档。已确认表示设备报告已应用包含预期键状态的文档。已拒绝表示设备拒绝了
包含预期值的文档，或者在 `UNSET` 时拒绝了省略该键的文档。待定包括仅收到文档的报告，
以及文档中的键状态不同的情况。从未上报包括仅进行过同步的设备。未验证表示无法核验
上报证据。两套分类各自的总和等于成员总数。静默可与任一上报类别重叠，表示观测时
最近一次记录的配置同步或报告已超过 72 小时。

显式查询计数会请求异步刷新。在过去 24 小时内有查询的意图，每五分钟最多启动一次刷新。
`observedAt` 记录 device-management 读取数据的时间。快照在十分钟后过期。观测不可用时返回 `UNKNOWN` 和原因。
同一范围内最近一次成功的快照可单独标注并显示。草稿、已暂停和已停用的意图返回
`NOT_OBSERVING`。计数是只读数据，无新鲜度 SLO。

标准意图的观测上限为 10,000 个成员。兼容的较大已发布意图最多可观测 100,000 个成员。
观测的处理预算为 20 秒，单份文档最多读取 4 KiB，文档总读取量最多为 128 MiB，
最多返回 128 个配置文件分组。超出文档预算的证据计入 `unverified`。
当配置文件分组超出上限时，设备组总数仍可用。

## 通过 GraphQL 编写和发布 {#author-and-publish}

意图通过自动化区域的 GraphQL 端点 `/api/automation/graphql` 编写，须以已登录的人员身份进行：所有变更都会拒绝代理或服务令牌（`AGENT_NOT_PERMITTED`），也会拒绝仅限于租户部分范围的成员。代理只能[提议新意图](../concepts/mcp.md#proposing-an-intent)，由人员批准。`createIntent` 需要 `intent:write`；`publishIntent` 和 `rollbackIntent` 还需要 `device:read`。规格是一个以字符串形式传入的 JSON 文档。下面这个示例要求已发布动态组 `quay-lamps` 第 3 版中的设备持有配置值 `dim` = `40`：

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

`ceiling.maxDevices` 限定目标最多可包含多少台设备。如果观测到的组成员数超出规格上限，发布会以 `CEILING_EXCEEDED` 被拒绝。此版本接受的上限为 **10,000** 台设备。成员数超过 10,000 的组会以 `TARGET_REJECTED` 被拒绝，`targetCode` 为 `TARGET_TOO_LARGE`。要覆盖更大的设备群，请发布多个意图，每个意图针对最多 10,000 台设备的组。

`automationInfo.limits.maxDevicesPerIntent` 报告准入上限。v1.12 在滚动升级期间及升级完成后均保持每个意图 10,000 台设备的上限。所有自动化和设备管理 Pod 都能读取较大规模的意图后，后续版本才可提高上限。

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
| `INVALID_WINDOW` | 影子报告的 `from` 或 `to` 不是 RFC 3339 时间戳，或者窗口的结束时间不晚于开始时间。 |
| `WINDOW_TOO_LARGE` | 报告窗口包含该意图超过 20,000 条已记录的状态和生命周期变化。请缩短窗口。 |

执行中的意图的 `lifecycle` 仍为 `SHADOW`。device-management 上的 `intentExecution` 会说明它是否在执行。


关于启用该区域、它的数据库登录和消息代理检查、批量变更告警以及 `dcctl disable-area`，参阅[运行自动化区域](../deployment/automation-area.md)。参阅[命令参考](../reference/dcctl.md#dcctl-intent)和 [兼容性策略](../deployment/versioning-policy.md#compatibility-surfaces)。

## 监看意图事件

使用租户登录参数运行 `dcctl intent status TOKEN --watch`，先显示当前生命周期和评估状态，再轮询新事件。使用 `-o json` 时会以 JSON Lines 格式输出 `snapshot`、`event` 和 `checkpoint` 记录。处理完记录后保存其游标，通过 `--watch --after CURSOR` 恢复，并使用事件 ID 对重试返回的事件去重。诊断信息写入 stderr。

在 GraphQL 中，使用 `intentEvents(token: "TOKEN", first: 25)` 重放最多七天的可用历史，或加上 `start: TAIL` 获取当前快照及日志末尾的游标。下一次请求将上一页的 `nextCursor` 作为 `after`，即使上一页为空也是如此。恢复时省略 `start`。在 `hasMore` 为真时继续读取，读完后等待再轮询。每页可请求 1 到 100 条事件。MCP 工具 `list_intent_events` 使用调用者自己的令牌读取一页，可传入游标。

此事件源记录生命周期、评估状态和所有者资格的变化，需要租户范围的 `intent:read` 权限。游标可在 24 小时内用于恢复。游标过期或日志已不覆盖其位置时，服务器返回 `CURSOR_EXPIRED`。请显式启动新的监看以获取当前快照，或重新请求可用的历史记录。将游标与签发它的意图和租户一同保存。

`dcctl` 将游标密钥预配到 automation 的运行时 Secret 中，并在恢复关系数据库时更换密钥。若自行管理该 Secret，请在 `intent-event-keys` 中存放用十六进制编码的 32 字节随机密钥。如需平滑轮换，请先将新密钥放在当前密钥之后，用逗号分隔。所有副本均可读取两把密钥后，将新密钥移到首位。旧密钥最后一次使用后请保留 24 小时。自行恢复关系数据库时，请在接收流量之前将整个密钥列表替换为一把新密钥。此前签发的游标需要重新开始读取。

## 审核已发布的意图 {#intent-promotion-review}

意图晋级审核是自动化 GraphQL 端点上的预览功能，每个租户默认关闭。使用拥有租户范围 `intent:actuation-policy` 权限的个人会话调用 `setIntentActuationPolicy(enabled: true)`。使用 `intent:read` 调用 `intentActuationPolicy` 读取策略。重新安装自动化功能区或轮换其令牌签发凭据后，需要重新开启审核。此策略仅开放审核：已批准的意图在另行[启动](#acting-intents)之前不会更改任何内容。

1. 使用租户范围的 `intent:read` 和 `device:read` 权限，对当前发布版本调用 `previewIntentActivation(token, version)`。需要近期已完成的观测，且日志涵盖同一版本和纪元下连续 24 小时的 `SHADOW` 状态。
2. 使用具有租户范围 `intent:write` 和 `device:read` 权限的个人会话，以相同的令牌和版本调用 `requestIntentActivation`，把预览返回的 `digest` 作为 `evidenceDigest`。审核人可通过带 `approvalDigest` 的 `previewIntentActivation` 读取固定的证据。
3. 每位审核人使用令牌、版本、`approvalDigest` 和当前审核轮次 `round` 调用 `approveIntentActivation`。审核人需要租户范围的 `fleet:operate`、`intent:read`、`device:read` 和 `device:write`，并在过去一小时内通过 TOTP 验证的个人会话中操作。审核人必须与申请人、所有者、发布者、草稿作者及其他审核人不同。设备组超过 100 台时，需要两位审核人。

每轮审核的投票窗口为 24 小时。批准有效期为七天。最后一天内，如果获批计划仍是当前计划，可使用相同摘要和 `renew: true` 调用 `requestIntentActivation`。续期需要重新投票，总有效期不得超过首次申请起 90 天。使用具有租户范围 `intent:write` 的个人会话调用 `revokeIntentApproval(token, approvalDigest)`，可撤销所有轮次。

等自动化和 user-management 完成升级后，再授予策略权限或使用审核。先发布未处理的 v1.18 草稿。如果发布版本的草稿作者未知，请重新编辑并发布后再申请审核。

## 允许一个已批准的意图执行 {#acting-intents}

可执行意图是预览功能，默认关闭。执行中的意图通过普通的[批量变更](./bulk-changes.md)，每次在少量设备上更改与其不一致的配置键。

只有 `class` 为 `OPTIMIZATION`、并且设置某个配置值（而不是清除该值）的意图才能执行。审核也会接受其他意图，但随后 `prepareIntentExecution` 会拒绝它们。请在发布前检查类别：要更改类别，必须编辑草稿并发布新版本，而且 `SHADOW` 中的 24 小时会重新开始计算。

**限制：仅适用于未[强制执行控制保持和声明](./enforcing-control-holds.md)的租户。** 租户强制执行期间，其期望配置对意图关闭。启动意图会被拒绝并返回 `DESIRED_CONFIGURATION_CLOSED`，已启动的意图不再创建批量变更，未完成的批量变更中剩余的行会以同一代码跳过。

### 开启 {#acting-intents-on}

1. 运维人员在 values 文件中将 `intentExecutionPreview.enabled` 设为 `true`，并用 `dcctl upgrade --values` 应用。请在所有 device-management 和 automation Pod 都运行 v2.1 之后再执行此操作。请在该文件中保留已有的自定义设置。
2. 拥有租户范围 `intent:actuation-policy` 权限的人员在 device-management 端点调用 `setIntentExecutionPolicy(enabled: true)`。使用 `intentExecutionPolicy` 读取该设置。
3. 让已发布版本完成[审核并获得批准](#intent-promotion-review)。
4. 在 automation 端点调用 `prepareIntentExecution(token, version, approvalDigest)`。它会再次检查批准和审核人，并把条款交给 device-management。此时尚不会执行任何操作。
5. 在 device-management 端点读取 `intentExecution(intentToken)`：确切的规格、已审核的设备数量以及批准的到期时间。
6. 使用读取到的 `termsDigest` 调用 `startIntentExecution(intentToken, termsDigest)`。它需要 `intent:actuation-policy`、`device:write` 和 `fleet:operate` 权限、你本人的登录会话，以及五分钟内验证过的第二因素。批量变更以你的名义运行，因此如果你失去这些权限，该意图会停止。

### 执行限制 {#acting-intents-limits}

- 每个意图同一时间只有一个批量变更，最多 50 台设备，每秒一台。两次变更至少间隔 15 分钟；如果已批准规格中的 `reconcile.minIntervalSeconds` 更长，则以它为准。
- 每台设备的更改次数不超过意图自身的每日限制。一个租户的所有意图合计最多使用其每日批量变更数的一半。
- 当一个批量变更中十分之一的设备失败，或十分之一的设备在一小时内没有上报时，意图会自动停止。少于 20 台设备的批量变更中，一台即会停止。
- 只更改已审核的设备。设备组中出现新设备、发布新版本、批准被撤销或过期、所有者失去访问权限，或审核人失去所需权限、其身份被重置或删除时，意图会停止并需要重新审核。
- 自动化区域每分钟确认一次批准，启动后的首次更改会等待首次确认。如果没有确认（例如该区域被禁用或无法访问），五分钟后不会再更改任何设备（`confirmedUntil`）。当确认恢复且批准仍然有效时，它会继续执行。
- 处于控制保持或声明之下的设备会被跳过；近期由人员配置过、已离开设备组或已具有该值的设备也会被跳过。每台设备在即将更改时都会再次检查。

### 停止 {#acting-intents-stop}

`stopIntentExecution(intentToken)` 需要 `device:write` 权限。它返回后，意图不会再更改任何设备，未完成的批量变更会被中止。`setIntentExecutionPolicy(enabled: false)` 对租户中的所有意图执行同样的操作。暂停或退役意图、发布其另一个版本，或撤销其批准，会立即将其停止；如果当时无法访问 device-management，它会在五分钟内停止。手动中止其未完成的批量变更会同时结束该许可，手动暂停则会在大约一分钟内结束该许可。

使用 `setIntentActuationPolicy(enabled: false)` 关闭审核时，会先停止租户中所有正在执行的意图，然后才返回。如果以 `WITHDRAWAL_UNCONFIRMED` 拒绝，则审核已关闭，但尚未确认所有意图都已停止。请重复该调用，直到成功。如果未得到确认，每个意图也会在五分钟内停止。

意图的批量变更不能手动启动或恢复。

一个批准只能启动意图一次。已停止的意图需要重新审核，重新打开开关不会重启任何意图。

停止后，已发送的值会保留。如需恢复，请先停止意图，然后[撤销批量变更](./bulk-changes.md#reverse)，其令牌见 `lastBulkChange`。

### 为什么没有动作 {#acting-intents-waiting}

| `waitingCode` 或 `stopCode` | 含义 |
| --- | --- |
| `WAVE_OPEN`、`WAVE_INTERVAL` | 上一个批量变更仍在等待结果，或下一个尚未到时间：距今不足 15 分钟，或不足更长的已批准间隔。 |
| `NOTHING_ELIGIBLE` | 目前没有既需要更改又允许更改的设备。 |
| `TENANT_WAVE_LIMIT` | 该租户的意图已用完其一半的每日批量变更数。 |
| `DESIRED_CONFIGURATION_CLOSED` | 该租户强制执行控制保持和声明。 |
| `AWAITING_CONFIRMATION` | 刚刚启动：批准的首次确认将在一分钟内到来。 |
| `WAVE_FAILED` | 无法创建或启动批量变更，例如租户正在运行的批量变更过多。系统会重试。 |
| `UNREVIEWED_MEMBER`、`TARGET_TOO_LARGE` | 已停止：设备组中有未经审核的设备，或设备数量超过已批准的上限。 |
| `AUTHORITY_REVOKED` | 已停止：启动该意图的人员失去了启动所需的某项权限。 |
| `PLAN_CHANGED` | 在首个批量变更之前已停止：已审核的计划不再是最新计划。 |
| `FAILURE_THRESHOLD`、`AMBIGUITY_THRESHOLD` | 已停止：失败或未响应的设备过多。 |
| `APPROVAL_WITHDRAWN`、`APPROVAL_EXPIRED`、`REVIEWER_LOST` | 已停止：批准不再涵盖该意图，或某位审核人不再符合条件。 |
| `INTENT_SUSPENDED`、`INTENT_RETIRED` | 已停止：有人暂停或退役了该意图。 |
| `USER`、`WAVE_ABORTED` | 由人员停止：使用 `stopIntentExecution` 或暂停批量变更，或中止批量变更。 |
| `INTENT_EXECUTION_OFF`、`TENANT_EXECUTION_OFF` | 该实例或租户不允许意图执行。 |
