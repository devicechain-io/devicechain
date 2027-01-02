---
title: 强制执行控制保持
---

# 强制执行控制保持

从 v2.0 起，平台运维人员可以把租户从 `SHADOW`（[控制保持](./control-holds.md)只做记录）切换到 `ENFORCE`（控制保持会拒绝操作）。强制执行处于[预览](../deployment/versioning-policy.md#preview-interfaces)阶段，在运维人员提出请求之前对所有租户都是关闭的，并且每次只为一个租户开启。升级绝不会开启它。

租户强制执行期间，有效的保持会拒绝它所覆盖的共享配置写入和命令，代码为 `CONTROL_HOLD`。人员自己直接发起的写入或命令仍会执行。批次、批量变更、活动、规则、智能体和服务账号会被拒绝。已经入队的命令在被保持覆盖期间不会发送。

:::warning 保持不是物理联锁

已经到达消息代理或设备的命令无法收回，已经下载更新的设备仍可能安装该更新。绝不要用保持代替物理上锁。

:::

## 租户需要放弃什么 {#costs}

只有通过 MQTT 3.1.1 发送给设备的命令，才会在发送前一直按保持进行检查。租户强制执行期间，其他到达设备的途径都会关闭；租户返回 `SHADOW` 后重新打开：

| 关闭的路径 | 停止的内容 |
| --- | --- |
| `MARK_COMMAND_SENT` | 使用 `markCommandSent` 领取命令的传输会被拒绝。 |
| `CONFIRM_COMMAND_DISPATCH` | 使用 `confirmCommandDispatch` 确认发送的传输会被拒绝。 |
| `HTTP_PULL` | 设备无法通过 HTTP 拉取命令，其确认也会被拒绝。 |
| `DESIRED_CONFIGURATION` | 期望配置不会推送到设备。 |
| `MQTT5` | MQTT 5 设备连接会停止。 |
| 固件更新 | 新的分配、发布步骤和下载会一直等待，直到租户返回 `SHADOW`。 |

通过 HTTP 拉取命令的设备，必须在其确认得到 `204` 回答之后才能执行该命令。过早执行的设备，可能会执行平台随后拒绝交给它的命令。

## 开始之前 {#before}

- **Kubernetes 1.30 或更高版本，以及由 `dcctl` 安装的发布镜像。** 本地构建、自定义镜像仓库或标签没有已验证的镜像列表。没有该列表，任何租户都不能强制执行。
- **update-management 功能区。** `default` 和 `full` 配置包含它。使用精简配置时，请先启用它。
- **没有 MQTT 5 监听器。** 在运行预览版 MQTT 5 监听器的实例上，租户会一直处于 `SHADOW`。就绪检查会列出 `MQTT5_EXCLUSION_UNPROVEN`。
- **在 v2.0 上、写入者普查已开启时创建的租户。** 请先开启普查，再创建以后需要强制执行的租户。未开启普查时创建的租户，或在 v2.0 之前创建的租户，永远不能强制执行，请求会返回 `TENANT_CREATION_HISTORY_UNAVAILABLE`。这类租户中的保持仍会继续记录。
- **命令通过 MQTT 发送的租户。** 只要有设备类型使用 `HTTP_PULL` 命令通道，或曾有命令交给 LoRaWAN、LwM2M 或 Sparkplug 传输，租户就会一直处于 `SHADOW`。
- **没有未完成的固件更新。** 只有当租户没有未完成的更新、也没有打开的下载时，固件路径才会关闭。请先让更新完成或取消更新，并放弃状态为 `UNKNOWN` 的更新。在此之前，`blockers` 会列出 `OTA_EXCLUSION_UNPROVEN`。
- **暂停自动化工作。** 切换之前已入队的命令会重新评估，并可能被拒绝。

## 1. 开启写入者普查 {#census}

只有在知道哪些进程可以写入该租户时，强制执行才是安全的。普查让 user-management 可以查看实例的 Pod。[更换设备](../user-guide/devices.md)也需要普查，并且对开启之前创建的租户同样有效。把以下内容加入值文件，并使用 `dcctl upgrade <provider> <instance> --values <file>` 应用，不要带 `--skip-infrastructure`：

```yaml
claimReadinessCensus:
  enabled: true
```

`dcctl` 会先检查 Kubernetes 版本，并自行提供镜像列表。请等 user-management、device-management 和 command-delivery 全部滚动完成。如需强制执行，请在此之后创建租户。

如果普查已开启但尚未就绪，创建租户会被拒绝。请排除原因，然后使用相同的 ID 重新创建。

## 2. 明确地把租户设为 SHADOW {#shadow}

请在 user-management 的管理 GraphQL 端点 `/api/user-management/admin/graphql` 使用实例管理员身份令牌。读取需要 `tenant:read`，更改需要 `tenant:write`。先读取当前策略，再使用其 `activationRevision` 设置 `SHADOW`：

```graphql
query Inspect($tenant: String!) {
  tenantControlAdmissionPolicy(tenant: $tenant) {
    requestedMode effectiveMode activationRevision effectiveRevision
  }
  tenantControlAdmissionReadiness(tenant: $tenant) {
    prepared active blockers { area code subject }
  }
  tenantControlActivation(tenant: $tenant) {
    requestId incarnation epoch phase effectiveMode active fenced blockers { area code subject }
  }
}
```

```graphql
mutation Shadow($tenant: String!, $revision: String!) {
  setTenantControlAdmissionPolicy(
    tenant: $tenant
    requestedMode: "SHADOW"
    expectedRevision: $revision
    reason: "Prepare for enforcement, change 642"
  ) {
    activationRevision effectiveRevision
  }
}
```

## 3. 把每条途径各使用一次 {#observe}

在切换前的七天内，当租户处于 `SHADOW` 时，请把以下操作各执行一次：

1. 更改一台设备的共享属性。
2. 通过批量变更更改共享属性。
3. 向一台设备发送命令。
4. 运行一个至少向一台设备发送命令的活动。

请使用会应答的测试设备，或为命令设置较短的 `expiresAt`。无人应答的命令会一直处于 `SENT` 状态直到过期（未另行设置时为七天），而第 4 步会等待它。命令必须真正发出。就绪检查会列出 `PATH_OBSERVATION_MISSING` 以及仍然缺少的途径。

## 4. 请求强制执行 {#enforce}

再次运行 `Inspect`。把 `activationRevision` 复制到 `expectedRevision`，把 `effectiveRevision` 复制到 `expectedEffectiveRevision`，并选择一个新的 `requestId`：

```graphql
mutation Enforce($request: ControlActivationRequest!) {
  requestTenantControlEnforcement(request: $request) {
    requestId phase active fenced blockers { area code subject }
  }
}
```

```json
{
  "request": {
    "tenant": "acme",
    "expectedRevision": "1",
    "expectedEffectiveRevision": "1",
    "requestId": "ops-642-enforce",
    "reason": "Reviewed for change 642",
    "confirmRouteClosures": false
  }
}
```

| `phase` | 应当怎么做 |
| --- | --- |
| `BLOCKED` | 没有任何更改。请处理 `blockers` 指出的问题，然后发送新的请求。 |
| `CONFIRM_ROUTE_CLOSURES` | 没有任何更改。请查看将要关闭的路径及其代价，然后带上 `confirmRouteClosures: true` 重复该请求。 |
| `CLOSING_ROUTES` | 某条路径仍在完成之前的工作。关闭会一直等到该租户没有任何命令处于 `SENT` 状态：请暂停自动发送，并让已发送的命令完成或过期。处于 `SENT` 状态的命令无法取消。请重复同一请求。 |
| `COMPLETE` | 当 `active` 为 true 且 `fenced` 为 false 时，租户已强制执行。 |

如果没有收到回答，请使用相同的值重复同一请求。不要同时为一个租户请求强制执行和返回 `SHADOW`：该请求可能以受阻告终，并且其路径保持关闭。返回 `SHADOW` 可以修复这种情况。

如果某个请求没有进展，user-management 的日志会给出原因。要放弃该请求，请调用 `abortTenantControlActivation`，并提供该请求的 `tenant`、`requestId`、作为 `expectedIncarnation` 的 `incarnation`、作为 `expectedEpoch` 的 `epoch`，以及 `reason`；该调用最长可能需要一分钟。返回 `SHADOW` 的请求只会排在尚未生效的请求之后，已关闭的路径会一直关闭，直到那个请求被中止或完成。

随后，在一台测试设备上放置保持，并向它发送一个批次命令。该批次会报告这台设备以 `CONTROL_HOLD` 被拒绝，`controlClaims` 会返回 `enforced: true`。

如果保持所覆盖的命令正在发往消息代理，保持会等待该命令。此时 `placeControlHold` 会返回要求重试的错误。请使用相同的 `requestId` 重复请求。`pendingControlHold` 显示正在等待的保持，`cancelPendingControlHold` 可以撤回它。

## 返回 SHADOW {#return}

```graphql
mutation Return($request: ControlActivationRequest!) {
  returnTenantControlToShadow(request: $request) {
    requestId phase active fenced blockers { area code subject }
  }
}
```

使用同样的变量，填入当前修订号、新的 `requestId` 和原因。该操作不要求通过就绪检查。返回会停在 `blockers` 中的 `CLAIMS_UNCONFIRMED`，直到你确认该租户的控制保持不再生效，即使没有任何保持也需要确认：

```graphql
query Claims($tenant: String!, $after: String) {
  tenantControlClaims(tenant: $tenant, after: $after) {
    generation live incarnation requestId epoch confirmed nextAfter
  }
}

mutation Confirm($request: ControlClaimsConfirmationRequest!) {
  confirmTenantControlClaims(request: $request) {
    requestId phase active blockers { area code subject }
  }
}
```

请读完 `tenantControlClaims` 的每一页。然后发送 `tenant`、`requestId`、`reason` 和 `incident`，并将 `incarnation` 填入 `expectedIncarnation`、`epoch` 填入 `expectedEpoch`、`generation` 填入 `claimGeneration`。如果期间有保持发生变化，请重新读取并确认。

返回会重新打开该请求关闭的所有路径。如果 `tenantControlActivation` 仍然列出已关闭的路径，请重复同一个返回请求。

关闭普查之前，请先把所有正在强制执行的租户返回 `SHADOW`。

## 升级之前 {#upgrade}

将实例升级到另一个版本之前：

1. 让每个强制执行的租户返回 `SHADOW`，并等到每个返回都为 `COMPLETE`。
2. 升级实例，并等待滚动更新完成。
3. 为每个租户重新请求强制执行。

如果另一个版本的 Pod 启动时租户仍在强制执行，其强制执行会以 `RECOVERY_REQUIRED` 停止。此后平台既不接受也不发送该租户的命令，直到运维人员让它返回 `SHADOW`。

在同一版本上使用 `dcctl upgrade` 应用修改后的配置值不需要这些步骤，前提是 user-management、device-management 和 command-delivery 的每个重启的 Pod 都在五分钟内重新就绪。

只有在 user-management 和 device-management 都作出响应后，command-delivery 才会启动。如果它们同时重启，所有租户的命令会在 device-management 恢复后稍晚一些继续。新的 command-delivery Pod 启动后约半分钟内（包括多副本滚动重启期间），强制执行的租户的部分命令可能被拒绝，并提示重试。重新发送即可。

如果某个设备已有命令在等待（例如因为它曾离线），后续发往该设备的命令将由投递扫描发送，默认每 30 秒一次，直到其队列清空。所有租户都是如此。如果持续向同一设备发送命令，这种情况可能与命令流持续同样长的时间。等待不会使命令重复发送，但在轮到之前就已过期的命令不会发送。

## 租户无法切换时 {#blockers}

| 阻碍 | 含义 |
| --- | --- |
| `TENANT_CREATION_HISTORY_UNAVAILABLE` | 租户在 v2.0 之前创建，或在未开启普查时创建。它会一直处于 `SHADOW`。 |
| `PATH_OBSERVATION_MISSING` | 上述四项操作中，有某一项在最近七天内未被观察到。 |
| `WRITER_UNVERIFIED`、`LIVE_OLD_WRITER` | 指出的 Pod 无法验证，或运行的是较早的版本。请完成滚动升级或移除该 Pod。 |
| `USER_MANAGEMENT_RELEASE_UNPROVEN` | 指出的 user-management Pod 不在已验证的镜像列表中。 |
| `ROUTE_CLOSURE_REFUSED` | 某条路径无法关闭。subject 字段说明原因，例如有设备类型使用 `HTTP_PULL` 通道。 |
| `MQTT5_EXCLUSION_UNPROVEN` | 实例运行了 MQTT 5 监听器，或无法证明没有该监听器。 |
| `OTA_EXCLUSION_UNPROVEN` | 固件路径仍处于打开状态，通常是因为租户有未完成的更新。请完成、取消或放弃该更新，然后重复该请求。 |
| `RECOVERY_REQUIRED` | 正在强制执行的租户有某个服务不再确认其强制执行状态。请把租户返回 `SHADOW`，然后重新请求强制执行。 |
| `ACTIVATION_KEY_MISSING`、`ACTIVATION_KEY_UNREADABLE` | 签名密钥已丢失，或实例根密钥无法打开它。请恢复密钥数据。 |

在发送过程中停止的 command-delivery 进程可能会阻碍所有租户。`blockedCommandPublishers` 会列出这些进程。当你确定某个进程绝不会恢复时，`assumeCommandPublisherSends` 会记录其发送可能已经送达。这些命令绝不会再次发送，该决定也无法撤销。
