---
title: 控制保持
---

# 控制保持

**预览。** 控制保持是某个人对一台设备、或对动态设备组的某个已发布版本所做的有记录的声明：*此人出于此原因保持这些点位，直到此时刻*。控制保持自 v1.11 起由 device-management 的 GraphQL API 提供，可能在次要版本中变更。

:::warning 保持只做记录。在此版本中它不拒绝任何操作。

不会有任何属性写入、命令、批量变更或计划因为存在保持而被阻止、延迟、取消或改道。每条声明都返回 `enforced: false`，没有任何设置、层级或开关可以开启强制执行。不要依赖保持来保护设备或人员：它是监督记录，不是联锁，也绝不能替代物理上锁。

:::

在此版本中，请用保持来记录谁出于什么原因接管了对什么的监督控制，并在后续版本开始据此行动之前，把保持、角色和流程准备就绪。

## 访问权限 {#access}

所有保持操作都需要 `control:hold` 权限。它不属于任何内置角色；租户管理员的 `*` 满足它，自定义角色也可以授予它。

- 只有**直接登录的人员**可以放置、续期或释放保持。代理、服务账号和服务会以 `INVALID_VALUE` 被拒绝，即使其令牌带有该权限。
- 访问范围被限制在租户某一部分（某个客户、某个组）的成员，只能保持、读取、续期和释放该部分之内的保持。范围之外的设备或保持，读起来与不存在的完全一样。
- 释放取决于访问权限，而不是放置者：任何拥有 `control:hold` 且能看到该保持的人都可以续期或释放它。记录会保留放置者和释放者。

请在升级到 v1.11 完全滚动完成之后，再把 `control:hold` 授予自定义角色，并在回退到更早版本之前移除这些授权；参见[角色](../user-guide/members-roles-and-customer-users.md)。

## 放置保持 {#place}

一个保持指明范围、覆盖的点位、原因和到期时间。

```graphql
# schema: device-management
mutation {
  placeControlHold(request: {
    scope: { kind: DEVICE, token: "pump-17" }
    points: [{ kind: ALL }]
    reason: "Impeller replacement, work order 4411"
    expiresAt: "2027-03-01T16:00:00Z"
  }) {
    token
    enforced
    holder
    expiresAt
    latestExpiry
  }
}
```

- **范围。** `DEVICE` 加设备令牌，或 `GROUP_VERSION` 加组令牌和动态设备组的某个已发布 `version`。其他类型都不能被保持。不指向任何对象的范围会以 `REFERENCE_VIOLATION` 被拒绝。
- **点位。** 单独的 `ALL`，或一到六十四个 `KEY` 点位，每个带有它所指的键。
- **原因。** 必填，最多 1024 字节。
- **到期时间。** 必须在将来，且最多为放置后七天。一个租户最多有一千个有效保持；再多一个会以 `LIMIT_EXCEEDED` 被拒绝。

对组版本的保持会在保持未释放期间让该版本的成员关系保持已解析。它不会阻止该组被删除。

## 续期与释放 {#renew-release}

`renewControlHold(token, expiresAt)` 把有效保持的到期时间提前或延后，但绝不超过 `latestExpiry`（放置后七天）。已过期或已释放的保持不能续期：请放置一个新的。

`releaseControlHold(token)` 立即结束保持。释放一个已释放的保持不会改变任何内容，并原样返回它。

保持在到期时间过去的那一刻即不再有效。此后不久（通常在一分钟内）它会被标记为 `releaseReason: EXPIRED`；在那之前它仍然没有 `releasedAt`，因此请按 `expiresAt` 判断是否有效，或使用 `liveOnly: true` 列出。

## 读取保持 {#read}

```graphql
# schema: device-management
query {
  controlClaims(criteria: { pageNumber: 1, pageSize: 50, liveOnly: true }) {
    results {
      token
      enforced
      holder
      reason
      scope { kind deviceToken groupToken groupVersion }
      points { kind key }
      expiresAt
    }
    pagination { totalRecords }
  }
}
```

`controlClaims` 按从新到旧列出声明，并可缩小到某一个 `scope`；`controlClaim(token)` 读取其中一条（无论是否已释放），对于不指向任何你可见对象的令牌返回 null。声明永不删除。`acquiredGeneration` 和 `releasedGeneration` 是十进制字符串：它们是 64 位计数器，用来给租户的声明变更排序。
