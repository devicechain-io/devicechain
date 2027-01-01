---
title: 运行自动化区域
---

# 运行自动化区域

自动化区域保存[声明式意图](../guides/intents.md)：每个意图指明一个已发布设备组应当保持的配置值。意图会被观察并据此报告，该区域本身不会写入设备。本页面向运维实例的人员：如何启用该区域、它需要什么、如何检查它的安全控制、批量变更告警意味着什么，以及如何关闭并重新开启该区域。

影子偏差计数将意图与 DeviceChain 的期望记录进行比较。使用 `dcctl intent counts TOKEN` 或 `intentConfigurationCounts` 可以查看同时基于期望记录和设备最近一次被接受的上报的计数。查看这些计数需要整个租户范围的 `intent:read` 和 `device:read` 权限。使用 `dcctl intent status TOKEN --watch` 或 `intentEvents` 可以跟踪生命周期和评估的变化。

`automationInfo.limits.maxDevicesPerIntent` 字段 报告准入上限。v1.12 在滚动升级期间及升级完成后均保持每个意图 10,000 台设备的上限。所有自动化和设备管理 Pod 都能读取较大规模的意图后，后续版本才可提高上限。

## 该区域在此版本中做什么 {#what-it-does}

- 它存储意图、意图的草稿规格和已发布版本，并在发布时向 device-management 检查意图。
- 它在 `SHADOW` 状态下评估每个已发布的意图：每个 Pod 每 15 秒从 device-management 读取到期意图的目标，同时最多两个，并把每个意图将会进行的更改记录在该区域自己的数据库中。[意图指南](../guides/intents.md#shadow-evaluation)介绍了它提供的状态、计划和影子报告。无法证明代理会拒绝匿名客户端的 Pod 在能够证明之前不会评估任何意图。启用告警后，Chart 会提供五条自动化告警。[告警手册](./alert-runbook.md)涵盖 `AutomationBrokerAcceptedAnonymousClient`、`IntentReconcilerBoundaryNotHeld`、`IntentEvaluationClaimsLost`、`IntentEvaluationsStalled` 和 [`IntentReconcilerBacklogged`](./alert-runbook.md#intentreconcilerbacklogged)。
- 它不会写入设备，也不会创建批量变更。已发布的意图处于 `SHADOW`。当租户管理员允许[一个已批准的意图执行](../guides/intents.md#acting-intents)（预览功能，默认关闭）时，该区域每分钟向 device-management 确认一次批准，由 device-management 决定并创建每个批量变更。这仅适用于未强制执行控制保持和声明的租户。
- [下文的告警](#canary)会在批量变更未经该许可却带有意图名称时立即通知你。
- 配置意图通过 GraphQL 和 `dcctl intent` 管理，而不是通过控制台。结果意图（预览版）位于控制台页面**运维 > 结果意图**。

## 启用该区域 {#enable}

`full` 配置文件会部署该区域。`default`、`telemetry` 和 `ingest-only` 配置文件不会部署，可用 `dcctl enable-area` 将其添加到其中任何一个：

```bash
dcctl enable-area local my-instance automation --dry-run
dcctl enable-area local my-instance automation
```

v1.18 的 `full` 实例已经运行该区域，因此升级到 v2.0 不会再添加它；为滚动升级规划连接预算时，请计入它在共享关系存储上的连接池。升级会在更改任何内容之前检查存储的连接预算；如果没有空间，升级会被拒绝，并在信息中指明该区域。对于由 `dcctl` 管理的实例，请用更大的 `--max-connections` 重新运行其最初的 `dcctl install` 命令，以提高集群的数据库连接预算，然后重试 `dcctl upgrade`。参见[稍后添加功能领域](./bootstrap.md#enable-area)。

启用该区域只会部署它，不会授予访问权限。读取意图需要 `intent:read`，大多数更改需要 `intent:write`。默认情况下，任何角色都不授予其中任一权限。预览、发布或回滚意图还需要 `device:read`。有 `intent:write` 或 `alarm:write` 就可以暂停意图。使用 `dcctl intent` 前，先把所需权限授予租户中的角色。

如果消息代理不对客户端进行身份验证，该区域会拒绝运行，`dcctl` 也会拒绝将其部署到这样的实例上。原因见下文。

## 该区域自己持有什么 {#credentials}

该区域被有意赋予比其他区域更少的权限：

| 内容 | 名称 | 说明 |
| --- | --- | --- |
| 数据库登录 | `<id>_automation`，位于 Secret `dci-<id>-rdb-automation` | 不拥有任何对象，只能读写该区域使用的行。Pod 使用它登录，绝不使用实例的登录。Pod 在启动时检查自己的权限，如果该登录能做的更多，就拒绝提供服务。 |
| 签发凭据 | Secret `dci-<id>-mint-automation` | 让 Pod 获取服务令牌。至少 32 个字符。 |
| 配置 | Secret `dci-<id>-config-automation` | 实例配置的精简副本，不含任何共享凭据。如果 Pod 拿到完整的实例文档，或精简集合之外的任何键，它会在启动时退出并列出这些键。 |
| 迁移配置 | Secret `dci-<id>-config-automation-migrate` | 只由迁移 Job 读取。 |
| 意图事件游标密钥 | Secret `dci-<id>-automation-intent-events` | Deployment 会挂载 `intent-event-keys`（如有）。 |

`dcctl` 管理全部五个 Secret。如果你自行管理，请把 `instance.areaDatabaseSecrets.automation` 设为数据库登录凭据 Secret 的名称。签发凭据的 Secret 默认为 `dci-<id>-mint-automation`。要使用其他名称，请设置 `instance.areaMintSecrets.automation`。如果你使用 `instance.existingSecret`，请提供两个精简配置 Secret，并将各自 `instance` 文档的 SHA-256 校验和分别填入 `instance.areaConfigChecksums.automation` 和 `instance.areaMigrateConfigChecksums.automation`。每当登录密码更改时，请把 `instance.areaDatabaseLoginGenerations.automation` 设为新值，这样 Pod 会重启并使用新密码。

该区域没有消息代理登录凭据。启用 `networkPolicy.enabled` 时，它的出站流量可到达集群 DNS、user-management、device-management、关系存储和 `networkPolicy.additionalAllowedCidrs` 中的网段。

### 迁移 Job {#migration-job}

该区域的 schema 由 Job `<id>-automation-migrate` 应用，它在每次安装和升级之前运行。它使用实例的登录，创建 schema，并向该区域的登录授予它被允许做的权限，不多不少。release 会等待它完成。

如果它失败，release 随之失败，不会向前推进任何内容；`dcctl` 会打印该 Job 的日志。修复日志指出的问题后再次运行升级：Job 只会应用尚未应用的部分。它的时间限制和重试次数是 `areaMigration.activeDeadlineSeconds` 和 `areaMigration.backoffLimit`。要自行查看：

```bash
kubectl -n dci-my-instance get job my-instance-automation-migrate
kubectl -n dci-my-instance logs job/my-instance-automation-migrate
```

## 消息代理边界检查 {#broker-boundary}

该区域不持有消息代理登录凭据，因此它的安全性取决于消息代理对每个客户端都进行身份验证。在启动时以及此后每 60 秒，该区域会打开一个不出示任何凭据的连接，并在消息代理应答后立即关闭。

- **如果消息代理在启动时放行该连接，** 该区域不会启动，日志会提示开启消息代理身份验证。
- **如果消息代理之后才开始放行，** Pod 会离开其 Service 端点（`/readyz` 返回 503）。需要通过消息代理检查的更改会失败并返回 `BOUNDARY_NOT_HELD`。你仍可暂停或退役意图、退役结果意图、撤销批准或关闭执行策略。Pod 不会重启。当某次检查无法判断（例如 TLS 不匹配），或三分钟内没有完成任何检查时，也会出现同样的情况。
- 在消息代理应答之前就被网络拒绝的连接（例如出站策略所致）视为被拒绝。
- 一旦之后的某次检查再次被拒绝，上述两种情况都会解除。

每次检查都计入 `devicechain_automation_broker_probe_total`，按 `result`（`open`、`refused`、`unreachable` 或 `inconclusive`）打标签。近期出现 `refused` 或 `unreachable` 结果都满足边界检查。`refused` 表示消息代理拒绝了该连接；`unreachable` 表示网络在消息代理应答之前就拒绝了它，例如出口策略可能造成这种情况。**`result="open"` 的任何增长，都表示消息代理放行了一个什么凭据都没出示的客户端。** 请开启消息代理身份验证，并确认该计数不再增长、Pod 回到其 Service 端点。

## 批量变更告警 {#canary}

只有 device-management 为[执行中的意图](../guides/intents.md#acting-intents)创建的批量变更才可以带有意图的名称。device-management 在 `devicechain_devicemanagement_bulk_change_intent_initiated` 中统计所有租户、任何调度状态下发起者以 `intent:` 开头的其他已存储批量变更。当计数大于零时，严重告警 `BulkChangesIntentInitiated` 会立即触发。它依赖 chart 的告警规则（`metrics.enabled` 和 `metrics.alerts`）。

请把触发的告警当作安全事件，而不是噪音：

1. **找到该批量变更。** 读取每个租户的批量变更并查看发起者，发起者会指明意图。
2. **保留证据。** 保持该批量变更原样，并保留自动化 Pod 和 device-management Pod 的日志。
3. **暂停涉及的正在运行的批量变更，** 使用[批量变更](../guides/bulk-changes.md)中描述的控制。
4. **暂停或退役被指明的意图，** 使用 `dcctl intent suspend` 或 `dcctl intent retire`，并查明是谁创建了该批量变更、他们拥有什么权限。
5. **用下文的 `dcctl disable-area` 关闭该区域，** 直到原因查明为止。这会保留它的数据。

同样的文字也在[告警手册](./alert-runbook.md#bulkchangesintentinitiated)中。只要这样的批量变更还存在，告警就不会自行消除。

## 关闭并重新开启该区域 {#disable}

`dcctl disable-area` 将该区域从运行中的实例移除，并保留其数据：

```bash
dcctl disable-area local my-instance automation --dry-run
dcctl disable-area local my-instance automation
```

- 它与 `dcctl enable-area` 使用相同的选项：`--kube-context`、`--dry-run` 和 `--escrow-file`。它需要 `tofu` 和保存实例状态的那台机器；如果你的 `dcctl` 与实例属于不同的 release，它会拒绝执行。
- 对于实例配置文件所部署的领域，它会拒绝执行。在 `full` 实例上，该区域属于配置文件的一部分，因此命令会指出这一点并且不更改任何内容；请使用不含该区域的配置文件，或保持开启并暂停或退役意图。
- 它会移除该区域的 Deployment 和迁移 Job，然后依次移除为便于查看而保留的失败迁移 Job 和 Pod、该区域的数据库登录，以及上述五个 Secret。只有在登录不拥有任何对象时才会将其删除；如果它拥有任何对象，命令会列出这些对象，不删除任何内容。
- **该区域的 schema 和数据行不会被触碰。** 意图、版本和事件仍然存在，租户清除仍会清除它们。
- 区域关闭期间，`dcctl intent` 会报告该实例不提供意图服务，意图既不被观察，也不能被更改。
- 之后的 `dcctl upgrade` 不会把该区域带回来。运行 `dcctl enable-area local my-instance automation` 即可：它会在同一份数据上创建新的登录和新的凭据。
- 被中断或中途被拒绝的运行，再次运行该命令即可完成。数据库恢复之后，如果该区域仍处于启用状态，`dcctl upgrade` 会重新创建它的登录和 Secret。

完整行为参见[再次移除领域](./bootstrap.md#disable-area)。

## 此版本中没有的内容 {#not-in-this-release}

意图不能发送命令，不能在强制执行控制保持和声明的租户中执行，也不能在未经审核并由人员启动的情况下执行。`ACTIVE` 未使用。
