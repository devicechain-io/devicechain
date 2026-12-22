---
title: 控制保持
---

# 控制保持

控制保持是某个人对一台设备、或对动态设备组的某个已发布版本所做的有记录的声明：*此人出于此原因保持这些点位，直到此时刻*。自 v1.13 起，原有的控制保持记录操作受[版本策略](../deployment/versioning-policy.md#preview-interfaces)保障。待处理的控制保持和强制执行仍处于预览阶段。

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

请把变量 `expiresAt` 设为未来七天内的 RFC 3339 时间戳。若只是短时间测试保持，请使用发送请求时刻起一小时之后的时间。

```graphql
# schema: device-management
mutation PlaceHold($expiresAt: String!) {
  placeControlHold(request: {
    scope: { kind: DEVICE, token: "pump-17" }
    points: [{ kind: ALL }]
    reason: "Impeller replacement, work order 4411"
    expiresAt: $expiresAt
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

声明的 `scopeState` 表示它的范围此刻能否解析为设备。`RESOLVED` 是正常的回答。`UNRESOLVED` 表示不知道该声明覆盖哪些设备，绝不表示它不覆盖任何设备：例如设备已不存在的设备声明，或已解析成员关系缺失的组版本声明；对于仍然有效的保持，平台会在大约一分钟内恢复其成员关系。读取该字段不会修复任何东西。对于访问受限的成员，已不在其访问范围内的设备或组返回 `UNRESOLVED`，与已不存在的设备或组完全相同。

## 询问准入会给出什么结论 {#admission}

`controlAdmission` 回答控制准入对最多 500 台设备中每台设备某个点位上的一个效果**会**给出什么结论。它只是证据：此版本不拒绝任何操作。任何回答都不会阻止、延迟或改道一次写入、一条命令或一次批量变更，`enforced` 始终为 `false`，`WOULD_REFUSE` 描述的是后续版本可能做的事，而不是此版本已做的事。该查询是只读的：不获取任何锁，不更改任何内容，也不修复任何内容。

```graphql
# schema: device-management
query {
  controlAdmission(input: {
    deviceTokens: ["pump-17", "pump-18"]
    pointKey: "setpoint"
    effect: { originClass: "MANUAL", kind: DIRECT }
  }) {
    claimGeneration
    observedAt
    enforced
    entries { deviceToken state outcome wouldRefuseCode claimToken }
  }
}
```

它需要 `device:read`。`pointKey` 是该效果所作用的属性键或命令键。

**效果。** `originClass` 为 `EMERGENCY`、`SAFETY`、`MANUAL`、`SCHEDULE` 或 `OPTIMIZATION`；此版本不认识的值按最低的 `OPTIMIZATION` 评估。`kind` 为 `DIRECT` 表示对一台设备的一个效果，为 `BULK` 表示扇出操作中的一个效果。平台服务描述它即将产生的效果，可以指定任意类别和任意 `writer`。其他所有调用方都按自身评估：人员、代理或服务账号如果指定了不是自己的 `writer`，或高于自身的类别，会以 `INVALID_VALUE` 被拒绝。你可以询问如果由你来做会怎样；不能以他人的身份询问。

**回答。** 每个条目都是针对租户声明的同一次观察评估的：`claimGeneration`（十进制字符串；从未持有过声明的租户为 `"0"`）和 `observedAt`，即用来判断到期时间的数据库时钟。每个请求的令牌对应一个条目，顺序与请求一致。

| `state` | 含义 | `outcome` |
| --- | --- | --- |
| `EVALUATED` | 已对该效果作出评估。 | `ADMITTED`、`MANUAL_OVER_HOLD` 或 `WOULD_REFUSE` |
| `DEVICE_NOT_FOUND` | 你可见的设备中没有使用该令牌的设备。 | null |
| `UNRESOLVED_SCOPE` | 某条指定了该点位的有效声明无法解析为设备，因此不知道它是否覆盖这台设备。 | null |
| `UNAVAILABLE` | 覆盖这台设备的某条已存储声明无法读取。 | null |

- `ADMITTED`：没有有效声明会拒绝该效果。没有任何声明覆盖的设备也是这个回答。
- `MANUAL_OVER_HOLD`：某个人直接在另一个人的保持之上操作。这不是拒绝；`claimToken` 指明该保持。
- `WOULD_REFUSE`：一旦开始强制执行声明，某条有效声明就会拒绝该效果。`wouldRefuseCode` 为 `CONTROL_HOLD` 或 `CONTROL_CLAIM`，`claimToken` 指明该声明。在此版本中，该效果仍会照常进行。

只有 `EVALUATED` 是证据。请把另外三种状态，以及任何你不认识的状态或结果，视为没有任何方向的证据，绝不要视为已准入。

`claimToken` 只会告知能够通过 `controlClaim` 读取该声明的调用方：没有 `control:hold` 时为 null；对于访问受限的成员，当声明在其访问范围之外时也为 null。结果和代码仍会告知。访问受限成员范围之外的设备返回 `DEVICE_NOT_FOUND`，与不存在的设备完全相同。

**没有 `control:hold` 时，访问受限的成员得到的回答只基于其访问范围内的声明。** 范围之外的声明，无论是否已解析，都不参与该成员的条目，就像它从未被放置过一样；并且该成员的 `claimGeneration` 为 null，因为租户中每一次声明变更都会推进这个计数器。平台服务以及任何拥有 `control:hold` 的调用方得到的回答基于租户的全部声明，并且始终会得到 `claimGeneration`。

**当证据完全无法读取时**，整个请求会以 GraphQL 错误代码 `CONTROL_ADMISSION_UNAVAILABLE` 失败，且不返回数据；它绝不会以条目的形式返回。请把该错误以及此查询的任何其他失败视为没有证据，不要让它决定你自己的操作是否继续。

## 命令记录了什么 {#command-evidence}

从 v1.11 起，命令投递会在现有检查通过后记录控制准入证据。单条命令、批次及其重试、活动周期和已批准的智能体提案中的命令均会记录此证据。命令和批次记录的 `originClass` [自 v2.0 起受兼容性保障](../deployment/versioning-policy.md#covered-interfaces)。控制准入的强制执行仍处于预览阶段。

- **询问的对象**是命令自身的效果：命令键、命令所记录的来源类别，单条命令为 `DIRECT`，批次、重试或活动为 `BULK`。活动的命令按 `SCHEDULE` 询问。已批准的智能体提案按 `OPTIMIZATION` 询问，并以提出该提案的智能体的身份询问，绝不以批准它的人的身份询问。
- **保存的内容**是 `ADMITTED`、`MANUAL_OVER_HOLD`，或后续版本将给出的拒绝代码（`CONTROL_HOLD` 或 `CONTROL_CLAIM`），以及评估该回答时所依据的声明代数。
- **没有任何功能依据它采取行动。** 记录的回答为 `CONTROL_HOLD` 的命令，其入队、下发和送达与回答为 `ADMITTED` 的命令完全相同。在此版本中，保持不会阻止、延迟或取消任何命令。
- **没有回答就记录为没有回答。** 当问题无法得到回答时，命令照常创建且不保存任何内容：设备管理在滚动升级期间仍是旧版本、无法访问或响应缓慢，或者其回答无法被此版本完整读取。未得到回答的问题绝不会被记录为 `ADMITTED`。读取有时间上限：每次询问一秒，整个批次五秒。升级前创建的命令，或在升级滚动期间由旧版本的命令投递服务器创建的命令，同样不保存任何内容。
- **命令投递服务器最多可在两秒内复用租户从未持有声明的证据。** 两秒从发送证据请求时开始计算。租户创建首个声明后的两秒内，已验证设备上的命令仍可能使用缓存，将结果记为 `ADMITTED`，声明代数记为 `0`。如果查询缓存时证据已过期，且命令入队还有可用时间，即使后台刷新仍在进行，服务器也会向设备管理服务查询当前证据。如果限时内没有收到回答，或缓存证据在写入记录前过期，证据字段保持为空。已批准的智能体提案始终需要重新查询。

对于有有效保持的租户，通常每条单独的命令会向 device-management 发送一次证据请求，批次中每组最多 500 台不同的设备会发送一次请求。在入队基准测试中，每次请求增加了几毫秒的延迟。对于从未持有过声明的租户，测试允许单条命令的 p99 延迟最多增加 1 毫秒，批次的 p50 延迟最多增加 5%。测试也会报告批次的 p99，并单独报告有有效保持的租户的延迟。这些数据仅供参考。

该记录留待后续版本据此采取行动，目前还不是 GraphQL API 的字段。要了解收集到了多少证据，请查看[指标参考](../deployment/metrics-reference.md#command-delivery)中的 `control_evidence_devices_total{path, outcome}`：升级完成后 `unavailable` 的占比如果持续存在，说明命令投递无法读取设备管理的回答；`shortcircuit` 统计未经询问而记录的设备数。

## v1.13 影子模式日志 {#shadow-journal}

v1.13 的所有租户均使用 `SHADOW`。同一优先级的保留会为人员发起的批量操作记录 `WOULD_REFUSE / CONTROL_HOLD`，包括保留发起人自己的命令批次和重试。命令是否入队仍由现有检查决定。

平台运维人员可以在管理 GraphQL 端点使用 `tenantControlAdmissionPolicy` 查看请求模式、生效模式和修订号。`setTenantControlAdmissionPolicy` 接受 `INHERIT` 或 `SHADOW`，以及当前修订号和变更原因。证据处理进程会在处理观察结果时刷新本地策略副本。

日志分别记录控制决策和命令入队或属性提交的实际结果。仅在读到世代号或命中两秒入队缓存时才记录该值。超时记录为 `UNKNOWN / TIMEOUT`。控制声明存储不可用时记录为 `UNKNOWN / CLAIM_STORE_UNAVAILABLE`。日志覆盖命令入队和现有的属性提交后观察。旧版本的 Pod 不会留下条目，进程崩溃或长时间中断也可能造成缺失。每小时的属性计数和命令入队摘要仍然可用。

## 检查租户就绪状态 {#control-readiness}

使用带有 `tenant:read` 的实例管理员身份令牌，在管理 GraphQL 端点查询 `tenantControlAdmissionReadiness(tenant: ...)`。通过 `effectiveMode` 和 `blockers` 检查当前状态。就绪结果不会启用强制执行。强制执行目前处于关闭状态，因此控制保留会立即记录。架构包含预览版待处理控制保留字段，但目前尚不会创建待处理控制保留。请等 user-management 完成滚动升级后，再判断短暂出现的 `DATABASE_GUARD_MISSING` 结果。

可选的写入者清单默认关闭。要将其纳入就绪检查，请在实例值中设置 `claimReadinessCensus.enabled: true`，然后通过 `dcctl upgrade --values` 应用。执行升级的身份需要有权创建用于列出 Pod 的命名空间 Role 和 RoleBinding。当 `dcctl` 提供已验证的发行镜像清单时，还需要有权创建 ClusterRole 和对应的绑定，以便创建 Kubernetes TokenReview 并读取节点，还需要有权在 `kube-node-lease` 命名空间中创建用于读取节点 Lease 的 Role 和 RoleBinding。命名空间 Role 还允许读取 `dc-nats` StatefulSet。新的 command-delivery 副本必须先通过 user-management 验证自身容器和节点，才能提供服务。此检查需要 Kubernetes 1.30 或更高版本。在更早版本的集群上，`dcctl` 会在进行任何更改之前拒绝 `claimReadinessCensus.enabled: true`。请使用实例的 `dc-nats` 服务和端口 4222。未知镜像和未验证容器仍可能被视为旧版写入者。本地构建、自定义仓库或标签，以及沿用旧镜像固定版本的升级，都不会提供已验证清单。此检查不影响控制保留是否阻止操作。
