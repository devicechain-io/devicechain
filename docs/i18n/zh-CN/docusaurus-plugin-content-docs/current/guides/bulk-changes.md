---
title: 设备批量变更
---

# 设备批量变更

使用 `dcctl bulk-change` 为多个设备规划、创建、启动、查询、暂停、恢复、中止或撤销 `config.set` 变更，并对结果不明确的行作出裁定。它设置或移除一个已声明的 SHARED 配置键。

批量变更自 v1.10 起提供，可通过 device-management GraphQL API（`createBulkChange`、`startBulkChange`、`bulkChange` 等操作列于 [GraphQL 模式参考](/reference/graphql/)）以及这些命令使用。自 v1.12 起，最初提供的 GraphQL 操作和 `dcctl bulk-change` 命令均受[兼容性策略](../deployment/versioning-policy.md#covered-interfaces)保障。连接到 v1.10 之前的服务器时，`dcctl` 会显示 **this instance does not serve bulk changes**。滚动升级到 v1.10 期间，发现的模式与处理请求的 Pod 可能不同，且只有已升级的 Pod 会应用行；**still upgrading; retry** 表示应等待后重试。API 不可用不会被报告为令牌不存在。

通过 `bulkChangeSnapshotCapabilities` 发现快照能力的功能自 v1.18 起受兼容性保障。

**预览功能。**针对快照执行 `config.set` 仍是需要显式启用的预览功能。`facets.set`、`devices.setEnabled`、`groups.membership` 和 `commands.send` 也处于预览阶段。这些功能的分级说明不会改变现有操作和命令行选项的兼容性保障。

只有实例已为其启用时变更才会执行：当数据库强制执行设备属性写入协议、且你的租户没有孤立属性行时，`dcctl bulk-change readiness` 会在可执行类型中列出 `config.set`。启动和恢复检查的正是这两项。

在 device-management 滚动部署（包括设置 `DC_FLEET_STRIPED_ACCOUNTING=true` 的部署）之后，创建基于快照的批量变更时，GraphQL 可能会返回错误码 `BULK_CHANGES_NOT_ACTIVATED`，消息为 `snapshot writers have not converged`。每个副本大约每 5 秒检查一次 Pod，检查结果必须连续 30 秒符合要求。所有 device-management Pod 都运行同一构建版本并启用 10 万设备快照预览功能后，等待约 35 秒，再提交同一请求即可。

要启用快照预览，请使用 `dcctl upgrade --values` 应用实例设置 `fleetSnapshotScalePreview.enabled: true`。所有 device-management 写入者均须使用相同的镜像引用和运行时镜像 ID。恢复快照变更时同样需要等待副本达成一致。如果旧副本返回 `OPERATION_NEWER_THAN_SERVER`，请等滚动升级完成后再试。控制台的进度计数 `BulkChangeProgress.retrying` 包含正在等待重试的设备。

## 访问权限 {#access}

通过 `--tenant`、`--email` 和 `--password` 以租户成员身份登录；需要第二因素时使用 `--otp`。通过 `--server` 和 `--tls` 选择主机，或使用 `--instance` 读取已声明的主机与 TLS 设置。

规划、创建、启动、恢复、撤销和裁定需要 `device:write` 与 `fleet:operate`。暂停和中止需要 `device:write`；读取需要 `device:read`。代理身份、服务身份及受范围限制的成员无法使用这些操作。已弃用的 `dcctl fleet-op` 名称仅保留 `readiness`。

## 在控制台发起变更 {#console}

使用可访问整个租户的个人账户登录。拥有 `device:read` 权限即可打开**运维 → 批量变更**。执行变更还需同时拥有 `device:write` 和 `fleet:operate`。可通过自定义角色授予这两项权限，通配符 `*` 也包含这两项权限。

1. 选择**发起变更**。搜索设备或粘贴最多 10,000 个令牌，每行一个。输入变更名称和一个已声明的 SHARED 配置键。选择值类型并输入值，或选择**移除设置**。
2. 设置下发速率、可选的暂停阈值和响应期限。选择**预览计划**，核对目标、接纳和拒绝总数以及拒绝示例。可以返回修改列表或设置，再次预览。
3. 选择**创建变更**，将目标固定并进入 READY 状态。如果没有收到响应，请在同一预览中重试，以复用请求令牌。如果已离开页面，请先检查列表，再决定是否创建其他变更。
4. 审核已封存的合约、摘要和设备明细。如果计划自预览后发生变化，请在批准前重新核对结果。勾选审核确认框并选择**启动变更**。控制台会提交所显示的服务器摘要。仅创建变更不会开始执行。

在详情页选择**暂停**可停止正在运行的变更继续下发。暂停后，检查限制，选择**预览恢复**，再选择**恢复**。如果放宽了合约限制或仍达到暂停阈值，则无法恢复。对于就绪、运行中或已暂停的变更，选择**中止**并确认后，将永久取消尚未下发的明细。即使失去 `fleet:operate`，只要仍有 `device:write` 就能暂停和中止。

对于已下发或已中止的原变更，选择**撤销变更**并预览受影响的明细。默认保护后续更改。覆盖这些更改需要近期完成第二因素验证。出现提示时，输入身份验证器中的验证码，验证成功后会重试一次。取消则不重试。如果尚未启用第二因素，请先设置身份验证器应用。选择**创建撤销变更**会生成一项独立的 READY 变更。按上述步骤审核并启动。撤销变更本身不能再撤销。

上述配置流程使用明确列出的设备。如果尚未激活或升级期间某个副本无法执行变更，请在激活或部署完成后刷新并重试。下文的终端示例适用于配置变更。

## 按设备列表顺序更新固件 {#firmware}

1. 在**运维 → 批量变更**中，当该类型可用时选择**发起变更 → 更新固件**。使用覆盖整个租户的个人账户，并具备 `device:read`、`device:write`、`fleet:operate`、`artifact:read` 和 `artifact:write`。如果你的配置档不包含 `update-management` 区域（`default` 和 `full` 配置档包含它），请使用 `--enable-area update-management` 启用。
2. 输入可用制品的令牌，再按发布顺序输入设备令牌。设置下发速率和并发上限。若需在预留其余设备前先确认第一台设备更新成功，请启用试运行选项。发布从试运行设备开始；其余设备开始的顺序不作保证。
3. 预览制品摘要、记录的签名者和目标。创建变更后审核封存的合约。如果创建响应丢失，用相同的请求和令牌重试。如果摘要或签名者发生变化，请先审核重新封存的合约，再批准变更。启动时使用封存合约的摘要。
4. 查看预留明细和每次尝试的确切结果。暂停和中止会停止新的预留。预留已经提交的明细仍可下发和结算。中止会取消仍处于计划状态的明细。控制操作的响应丢失后，请重新读取变更。结果未知的尝试仍占用一个名额。运维人员取消尝试后会释放名额，无需扣减失败预算。首台设备试运行失败时，变更会暂停并显示原因。要更新其余设备，请创建新的变更并批准其合约。
5. 当更新结果未知，或更新服务连续 7 天未就某条明细作出应答时，该明细会变为 `AMBIGUOUS`。检查设备后，按[处理结果不明确的明细](#resolve)记录你的裁定。如果首台（试运行）设备的明细结果不明确，变更会暂停。请先裁定该明细（还需要 `artifact:write` 和最近验证过的第二因素），然后恢复变更。裁定为已确认时，其余设备继续更新。裁定为失败时，恢复会被拒绝：请创建新的变更。如果设备被更换，控制台会显示该明细因此停止。本次变更不会更新替换后的设备。如果不想继续等待结果未知的更新，还要在 update-management 中调用 `abandonUnknownUpdate`，把该明细的 `otaAssignmentToken` 作为 `assignmentToken`，并填写 `reason`（需要 `artifact:write`）。在依赖结果之前，请先核对设备正在运行的版本。

设备管理 GraphQL API 提供相同的流程。请在 `bulkChangeReadiness.kindAvailability` 中确认 `ota.assign` 已启用且协议为 4。预览和创建使用相同的 `request` 变量，例如：

```json
{"request":{"token":"meter-firmware-1","name":"Meter firmware","kind":"ota.assign","deviceTokens":["meter-001","meter-002"],"otaAssign":{"artifactToken":"meter-fw-2","maxInFlight":1,"canaryFirst":true},"safety":{"maxPostsPerSecond":1}}}
```

```graphql
query Preview($request: BulkChangeCreateRequest!) { planBulkChange(request: $request) { otaContract planDigest contractDigest admittedCount refusedCount } }
mutation Create($request: BulkChangeCreateRequest!) { createBulkChange(request: $request) { token contract planDigest contractDigest } }
mutation Start($token: String!, $digest: String!) { startBulkChange(token: $token, contractDigest: $digest) { dispatch } }
query Lines($token: String!) { bulkChangeLines(token: $token, criteria: {pageNumber: 1, pageSize: 20}) { results { ordinal posting code detail otaAssignmentToken otaAttemptToken } } }
```

创建后请比较两个摘要。使用 `bulkChange` 查询当前状态，使用 `pauseBulkChange` 或 `abortBulkChange` 停止下发。恢复时先调用 `previewBulkChangeResume`，再使用预览合约摘要调用 `resumeBulkChange`。查看 OTA 明细需要 `artifact:read`。调用 `bulkChangeEvidenceExport` 检查签名证据或下载证据，还需要同时具备常规导出权限和 `artifact:read`。

## 向多台设备发送命令（预览） {#commands}

`commands.send` 类型的批量变更会向列表中的设备（最多 10,000 台）发送同一条命令及相同参数，并记录每台设备的结果。**已发送的命令无法撤销**，因此该类型不支持撤销变更。

1. 在**运维 → 批量变更**中，选择**发起变更 → 发送命令**。使用覆盖整个租户的个人账户，并具备 `device:read`、`device:write`、`fleet:operate`、`command:read` 和 `command:write`。
2. 输入设备，选择命令并填写参数。表单以列表中的第一台设备为准。预览会检查每台设备：已禁用的设备，或其已发布配置文件不接受该命令或参数的设备，会被拒绝并给出原因。
3. 设置下发速率、暂停阈值和响应期限。该期限也是命令等待设备的最长时间。
4. 创建变更，审核封存的合约，然后启动。

发给每台设备的都是普通命令：维护窗口、[控制保持](./control-holds.md)、设备更换和租户的命令上限，与向该设备单独发送一条命令时完全相同。如果其中任何一项拒绝了命令，明细会显示相同的原因。命令会出现在设备的命令历史中，变更明细会显示其命令令牌。

| 明细 | 含义 |
| --- | --- |
| `CONFIRMED` | 设备报告命令执行成功。 |
| `FAILED` | 设备拒绝了命令，或命令未送达即已结束。 |
| `AMBIGUOUS` | 结果未知。命令可能已经执行。 |
| `REFUSED` | 从未向该设备发送命令。代码说明原因。 |

结果不明确的明细绝不会再次发送，恢复变更时也不会。设备的应答只在命令过期之前有效：过期之后的应答会被忽略，与单条命令相同。请检查设备并[记录你的裁定](#resolve)，该类型还需要 `command:write`。如果命令服务连续 7 天未就某条明细作出应答，该明细也会变为 `AMBIGUOUS`；如果该应答之后到达，明细会采用它。仍在等待设备的命令不属于结果不明确：其明细会保持未结状态，直到命令本身过期。如果删除的设备其命令可能已经发送，该明细会保留为 `AMBIGUOUS`，代码为 `TARGET_ERASED`。

**暂停**会停止发送新命令。**中止**会永久停止发送。暂停或中止时已在进行的发送，在大约 30 秒内仍可能完成。如果批准变更的人失去权限，变更也会暂停，不再发送任何命令。已发送的命令无法撤回，其结果仍会陆续到达。该类型不支持导出签名证据。

在 GraphQL API 中，请先确认 `bulkChangeReadiness.kindAvailability` 中的 `commands.send` 可用且协议为 5，然后使用与其他变更相同的操作。在每条明细上读取 `commandToken`：

```json
{"request":{"token":"dim-lamps-1","name":"Dim lamps","kind":"commands.send","deviceTokens":["lamp-001","lamp-002"],"commandsSend":{"command":"dim","payload":"{\"level\":40}"},"safety":{"maxPostsPerSecond":10,"failureThreshold":5,"settleDeadlineSeconds":3600}}}
```

要向设备组发送命令，或不需要批量变更的预览和暂停阈值，请使用[命令批次](./commanding-a-fleet.md)。

## 规划与创建 {#plan-and-create}

准备 UTF-8 文件，每个非空行包含一个设备令牌，或重复指定 `--device TOKEN`。只能选择一种目标来源。最多接受 10,000 个输入令牌和 1 MiB 文件数据。

```bash
cat > devices.txt <<'EOF'
meter-001
meter-002
EOF

dcctl bulk-change plan --kind config.set --key mode --value eco --type STRING --devices-file devices.txt --tenant acme --email operator@example.com --password <password>
dcctl bulk-change create --kind config.set --key mode --value eco --type STRING --devices-file devices.txt --tenant acme --email operator@example.com --password <password> -o json
```

规划不写入数据，会报告接受与拒绝的数量、拒绝详情以及服务器摘要。创建将目标冻结为 READY，并返回合同及其摘要。不存在的设备成为被拒绝的行。

使用 `--value V --type T`，类型可为 STRING、LONG、DOUBLE、BOOLEAN 或 JSON；也可使用 `--unset`，此时不提供值与类型。STRING 允许空值。可选限制包括 `--max-posts-per-second`（默认 10，最大 50）、`--failure-threshold` 和 `--ambiguity-threshold`（正整数，省略表示无限制），以及 `--settle-deadline`（默认 24h，范围 60s–168h，可使用时长或整数秒）。

默认令牌是 `tenant || 文件原始字节 || kind || 规范化意图` 的 SHA-256。重复的 `--device` 值使用有序 JSON 数组代替文件字节。完全相同的请求返回原变更；同一令牌用于不同请求会产生冲突。文件换行符会影响令牌。通过 `--token` 显式指定令牌，通过 `--name` 指定显示名称；名称默认等于令牌。使用默认令牌修改限制可能引发冲突：新请求应选择新令牌。

## 审核与启动 {#review-and-start}

审核创建操作返回的合同，再将服务器返回的完整 `contractDigest` 复制到 start 命令。客户端从不计算批准摘要。

```bash
dcctl bulk-change start <token> --contract-digest <reviewed-server-digest> --tenant acme --email operator@example.com --password <password>
dcctl bulk-change status <token> --watch --tenant acme --email operator@example.com --password <password>
```

状态始终分别显示分发状态和证据状态。退出码：

| 退出码 | 含义 |
| --- | --- |
| 0 | DISPATCHED 且证据为 CLOSED |
| 1 | 未使用 watch 时仍在进行、未知状态、中断或错误 |
| 3 | PAUSED |
| 4 | ABORTED，即使证据仍为 OPEN |

DISPATCHED 且证据为 OPEN 表示仍在等待设备结论。Watch 持续轮询，直到证据关闭、变更暂停或中止，或你中断等待。使用 `-o json` 时，每次采样在独立的一行输出一个 JSON 对象。

## 查询行 {#inspect-lines}

即使下发已经完成，控制台仍会显示操作的**最近一次错误**及其发生时间。**正在重试**单独统计等待重试的行数。对应的 GraphQL 字段是 `lastErrorCode`、`lastErrorAt` 和 `progress.retrying`。

等待重试的行显示**当前待重试的错误**。发生可重试错误后成功下发的行显示**已恢复的错误**。被拒绝、跳过、取消或处于其他状态的行，如果有可重试错误记录，则显示**最近可重试的错误**。如果有该行的错误时间，控制台也会显示。旧版 GraphQL 服务以及开始按行记录错误时间之前的重试可能只提供错误代码。

`RATE_LIMIT` 等待显示为**速率控制**。当操作、租户或实例达到下发速率上限时，下发会等待额度恢复。

客户端按输入序号读取所有页面。筛选由服务器执行。JSON 包含应用状态、结论、证据依据、修订号、错误和标识符擦除信息；CSV 会正确引用逗号、引号和换行符。

```bash
dcctl bulk-change lines <token> --posting POSTED --settlement AMBIGUOUS -o csv --tenant acme --email operator@example.com --password <password>
dcctl bulk-change lines <token> --devices-file devices.txt -o json --tenant acme --email operator@example.com --password <password>
```

可选的 `--devices-file` 按序号关联原始文件，添加 `inputToken`，明确标记为调用者提供的来源信息，与服务器的 `targetToken` 分开。请使用顺序一致的原始文件。重复令牌的规范化方式与创建时相同。已擦除的标识符保持隐藏。空结果可能表示行记录已过期而头记录仍保留；头记录不存在则返回错误。

## 暂停、恢复与中止 {#pause-resume-and-abort}

```bash
dcctl bulk-change pause <token> --tenant acme --email operator@example.com --password <password>
dcctl bulk-change resume <token> --max-posts-per-second 2 --tenant acme --email operator@example.com --password <password>
dcctl bulk-change abort <token> --tenant acme --email operator@example.com --password <password>
```

暂停会停止应用新的行，直到恢复。恢复时省略的限制保持不变。Resume 接受速率和阈值选项，以及可选的 `--contract-digest`；省略摘要时，客户端请求服务器恢复预览并使用返回的摘要。本版本拒绝放宽合同，也拒绝在阈值仍被触及时恢复。

中止会永久取消尚未应用的行。已应用的行继续等待结论，证据可能仍为 OPEN。控制隔离锁超时会返回错误；请先查询状态，再决定下一步。

## 撤销批量变更 {#reverse}

撤销是一个新的批量变更，它逐行恢复每台设备在原变更之前的值。只有处于 DISPATCHED 或 ABORTED 的批量变更可以撤销，撤销本身不能再被撤销。

```bash
dcctl bulk-change reverse <token> --token <reversal-token> --tenant acme --email operator@example.com --password <password>
dcctl bulk-change reverse <token> --token <reversal-token> --create -o json --tenant acme --email operator@example.com --password <password>
```

不加 `--create` 时不写入任何内容：服务器报告将撤销多少行、多少行在原变更应用后又被修改、多少台设备已被擦除、多少行已由其他撤销恢复、多少行从未应用，以及各项摘要。加上 `--create` 后，撤销以 READY 状态创建。审核其合同，并像其他批量变更一样使用其 `contractDigest` 启动。以相同的 `--token` 和相同的请求重复 `--create` 会返回第一次创建的撤销。

`--token` 为必填项，用于标识该撤销；`--name` 默认与其相同。`--ordinals 1,4,9` 仅撤销原变更中的这些行；省略时撤销所有已应用的行。速率、阈值和 `--settle-deadline` 选项与创建时相同。

如果某行的值在原变更应用后又被修改，该行会以 CHANGED_SINCE 被拒绝，因此之后的修改不会被意外覆盖。若仍要应用，请添加 `--override-changed`（所有选中的行）或 `--override-ordinals 4,9`（仅这些行）。创建带覆盖的撤销需要在最近五分钟内验证过的第二因素；参见[第二因素](#second-factor)。

## 裁定不明确的行 {#resolve}

当截止时间之前没有任何设备证据作出判定时，该行变为 AMBIGUOUS。人员可以为其记录结论：

```bash
dcctl bulk-change resolve <token> --ordinals 3,7 --verdict confirmed --note "checked on site" --tenant acme --email operator@example.com --password <password>
dcctl bulk-change resolve <token> --all-ambiguous --verdict failed --note "devices offline since the outage" --tenant acme --email operator@example.com --password <password>
```

使用 `--ordinals` 选择行，或使用 `--all-ambiguous` 选择所有不明确的行。`--verdict` 为 `confirmed` 或 `failed`，`--note`（1 到 1000 个字符）说明原因。非不明确的行保持不变。结论是人员的判断，而非设备证据：如果之后的上报与其矛盾，该行保留结论并设置证据标记，可在 `lines -o json` 中看到。裁定始终需要近期的第二因素。

## 第二因素 {#second-factor}

裁定以及创建带覆盖的撤销，都需要你本人登录并在最近五分钟内验证过第二因素。没有第二因素的账户会被拒绝；请先设置身份验证器应用。代理身份和服务身份始终被拒绝。

dcctl 在命令开始时登录，因此通过 `--otp` 提供的代码通常足够新。如果服务器仍要求更新的验证（例如登录时使用了恢复码，此处不算数），命令会重新登录一次，并在终端中请求新的身份验证器代码。没有终端时，命令会停止并提示 `--otp`：请使用新代码重新运行命令。只有在该拒绝之后才会重新发送请求，而该拒绝不会写入任何内容。

## 签名证据 {#signed-evidence}

签名证据自 v1.16 起受兼容性策略保障。

批量变更的证据可以导出为一个已签名的文件：其中包含它的合约和审批、每个目标的投递与结算结果以及它的日志，取自实例所记录内容的同一个一致视图。审计人员无需访问实例即可离线验证该文件。处于 `DISPATCHED` 或 `ABORTED` 状态的变更，在其证据保留期内都可以导出；`OPEN` 证据表示部分结果仍可能结算，之后再次导出即可包含它们。文件中含有已审批的配置值以及提出和审批该变更的人员姓名，请像保管这些记录一样保管它。

**实例运维人员一次性设置签发者并分发其信任文档。** 使用持有 `settings:write`（初始化）或 `settings:read`（信任文档）的身份登录，不选择租户：

```bash
dcctl bulk-change evidence initialize --server dc.example.com --tls --email operator@example.com --password "$DC_PASSWORD"
dcctl bulk-change evidence trust --out trust.json --server dc.example.com --tls --email operator@example.com --password "$DC_PASSWORD"
```

在 `initialize` 运行之前，所有导出都会以 `EVIDENCE_UNAVAILABLE` 被拒绝。`trust` 会打印签发者 ID，并写出公开信任文档：实例的证据密钥，以及每个密钥的激活、停用或撤销时间。请通过你自己的渠道，而不是通过他们正在核查的实例，把该文档和签发者 ID 交给审计人员。在任何密钥变更之后以及恢复之后，请重新获取并再次分发：只有当验证者的信任文档写明某个密钥已被撤销时，该密钥才会验证失败。恢复较旧的备份可能会带回较旧的密钥注册表；在恢复导出之前，请把恢复后实例的信任文档与你最后一次分发的文档进行比较。同样的操作也在 device-management 的管理 API `/api/device-management/admin/graphql` 上提供，该 API 只接受身份令牌。

**租户成员负责导出。** 需要 `device:read` 和 `fleet:export-evidence`、整个租户的成员资格以及 HTTPS：

```bash
dcctl bulk-change evidence export CHANGE --out change.dcevidence --tenant TENANT --server dc.example.com --tls --email you@example.com --password "$DC_PASSWORD"
```

只有当文件完整到达、并且写明了你的租户和该变更时，才会写入 `--out`；失败或中断的下载会保持 `--out` 原样不变。`EVIDENCE_BUSY` 表示实例正在准备其他导出，请稍后重试。**still upgrading; retry** 表示请求到达了一个尚未提供证据的副本。

导出检查和下载都要求你令牌所属的登录会话仍然有效，下载在发送文件之前会再次检查。一旦你退出登录，或你账户的会话被终止，使用该登录会话令牌进行的检查或下载都会被拒绝，即使令牌尚未过期。请使用符合条件的成员资格和权限重新登录。

**审计人员负责验证**，使用运维人员提供的信任文档和签发者 ID，以及该文件必须属于的租户：

```bash
dcctl bulk-change evidence verify change.dcevidence --trust trust.json --issuer ISSUER --tenant TENANT --change CHANGE
```

`verify` 只读取本地文件。任何检查失败时它都会以非零状态退出；只有在全部检查通过之后，才会打印签发者、租户、变更、捕获时间、证据状态以及所用信任文档的 ID。签名证明的是实例在捕获时（按签发者的时钟）所记录的内容，而不是设备的陈述。

### 限制 {#evidence-limits}

每次导出都有上限。证据超出某项限制的变更会被拒绝；系统绝不会生成不完整或拆分的文件。

| 限制 | 值 |
| --- | --- |
| 文件大小（含签名） | 128 MiB（134,217,728 字节） |
| 文件中的单条记录 | 1 MiB |
| 一次导出中的目标数 | 10,000 |
| 一次导出中的日志事件数 | 50,000 |
| 发送第一个字节之前的捕获、暂存和签名 | 30 秒 |
| 服务器上的一次下载（含传输） | 120 秒 |
| `dcctl` 中的一次下载 | 180 秒 |
| 一个 device-management 副本上进行中的导出 | 2 个，每个租户最多 1 个 |
| 每个副本的暂存卷（`evidenceSpoolMiB`） | 最小 288 MiB，默认 320 MiB |

下表列出常见的导出拒绝原因。这些响应不会附带证据文件。

| 状态 | 代码 | 含义 |
| --- | --- | --- |
| 404 | `EVIDENCE_NOT_FOUND` | 缺少令牌、令牌无效，或租户内没有匹配的变更。 |
| 409 | `EVIDENCE_NOT_READY` | 变更仍在进行，或在记录计划前已中止。 |
| 410 | `EVIDENCE_PURGED` | 证据保留期已结束，或部分证据已被清除。重试会得到相同的结果。 |
| 413 | `EVIDENCE_TOO_LARGE` | 该变更的证据是完整的，但超出了上表中的某项限制。重试会得到相同的结果：该变更无法导出为单个签名文件。 |
| 429 | `EVIDENCE_BUSY` | 该副本已在准备两个导出，或已在为你的租户准备一个导出。请在 `Retry-After` 指定的间隔之后重试。 |
| 503 | `EVIDENCE_UNAVAILABLE` | 无法准备导出。请检查签发者是否已初始化、暂存磁盘是否可用。捕获超过 30 秒也会返回此代码并丢弃暂存内容。 |

## 容量规划 {#sizing}

运行批量变更会增加关系型数据库（Postgres）的写入负载。在单个租户以每秒 50 次投递的上限运行时测得：Postgres 主库刷写预写日志（WAL）的频率约增加 40%，CPU 用量约增加 0.3 个核心。NATS JetStream 的负载没有变化。

请将 Postgres 和 NATS JetStream 放在不同的磁盘上。在共享磁盘上，额外的 fsync 会与 JetStream 自身的写入排队，可能提高消息确认的延迟。

所有选项请参阅[命令参考](../reference/dcctl.md#dcctl-bulk-change)。
