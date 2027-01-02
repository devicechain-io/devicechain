---
sidebar_position: 9
title: 运行边缘服务
---

# 运行边缘服务 {#running-the-edge-services}

DeviceChain 有三个组件位于平台边缘，它们都与周围的无状态服务不同：

- [Sparkplug-B 接入](../concepts/sparkplug.md)和 [LwM2M 接入](../concepts/lwm2m.md)是**权威在线状态传输**。它们会被*明确告知*设备何时连接和断开，而不是根据静默推测。
- **边缘代理**是运行在现场设备上的独立二进制程序。到云端的链路中断时，本地缓冲；连接恢复后转发。

三者都以单实例运行，并持有数据库中不存在的实时状态，但重启代价各不相同。本页介绍实例数量及原因、故障切换损失、在线状态的保证与限制，以及应监控的内容。

了解协议功能或设备如何映射到平台，请阅读 [Sparkplug-B](../concepts/sparkplug.md)、[LwM2M](../concepts/lwm2m.md)或[设备在线状态](../concepts/device-presence.md)。

两个接入服务都**需主动启用**，不在默认功能领域集合中。两者都硬性依赖设备管理服务，由它解析产出的事件。

## 各组件单实例运行的原因 {#one-instance-each-and-the-reasons-differ}

每个组件有自己的单实例原因，并非同一策略套用三次。

| 服务 | 为什么只有一个 | 第二个实例的影响 |
|---|---|---|
| **Sparkplug 接入** | 每个来源都作为 Sparkplug **Host Application（主机应用）**加入消息代理。同一租户的来源可用不同的 `hostId` 共用消息代理。启用命令时，每个代理只能配置一个来源。 | 发布冲突的主机 STATE，每条消息接入两次。 |
| **LwM2M 接入** | DTLS 是**绑定在一个 UDP 套接字上的有状态会话**。 | 备用实例也绑定套接字时，会静默接收并丢弃分配给它的报文。流量消失，不会明确报错。 |
| **边缘代理** | 独占本地缓冲目录，并使用一个云上行身份。 | 共用目录的两个实例冲突于文件锁；共用身份的两个实例反复将对方踢下上行连接。 |

两个接入服务不仅靠文档要求，还由平台强制约束：

- **所有权租约。** Pod 必须先获得 30 秒租约才能连接 Sparkplug 来源或接受 LwM2M 注册。未配置凭据时，LwM2M 只绑定用于健康检查的套接字，不获取租约。
- **有界重叠。** 两个 Pod 同时服务的窗口，最多是租约窗口加一个续约间隔（续约间隔约十秒）。失去租约的主实例只有下一次续约察觉后才自我驱逐，随后还需要释放消息代理或 DTLS 状态。因此重叠被限制，但没有消除。
- **没有写入屏障。** 两条路径都没有阻止旧主实例写入的机制。虽然携带租约 epoch，接入路径不按它拒绝写入。
- **chart 拒绝。** 任一领域超过一个副本时 chart 拒绝渲染。限制针对领域本身，不针对发布策略，因此将 `strategy` 覆盖为 `RollingUpdate` 不能绕过。

主动结束自己的 Pod 会在退出时释放租约，替代实例启动后立即获取。Pod 判定无法继续服务时会主动结束；LwM2M 接入中包括领导任期无法建立，或 CoAP/DTLS 传输停止读取。30 秒等待只适用于**突然**丢失，没有机会释放租约的节点故障、`SIGKILL` 或内存不足终止。

:::warning 两个接入服务都没有 Pod 中断预算
chart 对单副本领域跳过中断预算，否则要求一个可用 Pod 的预算会完全阻止节点排空。因此排空边缘服务所在节点会**停止该传输**，直到 Pod 重新调度并取得租约。恢复自动进行，但不是即时恢复，应优先主动发布，而不是排空节点。
:::

## 故障切换的代价 {#what-a-failover-costs}

两个服务都将重启和领导权交接视为常规操作，并自动恢复，但恢复内容不同。

| | Sparkplug 接入 | LwM2M 接入 |
|---|---|---|
| **在线状态** | 新主实例要求节点重新宣告。如果读取设备状态、发送请求或完成探测失败，可能要到后续检查时才会发现断开。 | 主实例恢复记录为在线且仍绑定凭据的设备，为每台设备重新计时，时长为 `maxLifetimeSeconds` 加 30 秒，无需探测休眠设备。 |
| **窗口内遥测** | 丢失。消息代理不会为未连接主机保留 DATA。 | 窗口内发送的报文丢失；可确认 CoAP 消息由设备重传。 |
| **被观察资源** | 不适用。 | **不会重新建立，见下文。** |
| **恢复时间** | 替代 Pod 调度与启动时间，加最长 30 秒租约窗口。 | 同左，再加套接字绑定时间。 |

:::danger LwM2M 观察关系在故障切换后丢失，不会自动重建
重启、发布或领导权交接会丢失所有 LwM2M 观察关系。在线状态会恢复，遥测却要等每个设备重新注册。采用默认注册有效期时，**健康设备可能一直显示在线，却连续一天甚至更久不发送任何数据**。参见[观察关系丢失](#lost-observations)。
:::

### 观察关系丢失 {#lost-observations}

这是本页最容易出乎预期的运维事实。

DeviceChain 要求 LwM2M 设备 **Observe（观察）**资源，使设备主动推送读数。观察关系只在建立它们的进程存活期间存在。重启、发布或领导权交接**会丢失全部观察关系，并且不会自动重建**。

设备只有**重新注册**后才恢复遥测。更新旧注册会收到 `4.04`。何时重新注册由设备决定。采用默认的 `86400` 秒注册有效期时，**健康设备可能在控制台一直显示在线，却连续一天甚至更久不发送任何数据**。

如果你无法容忍这段中断，请缩短设备请求的注册有效期，代价是注册更新更频繁。降低 `maxLifetimeSeconds` **不能**缩短中断：设备不会得知该上限，仍按自己的时间安排更新。请将上限设为至少与你的设备请求的最长有效期相同。即使没有交接，设备超过上限加 30 秒才更新注册，也可能被标记为离线。参见 [LwM2M 设置](#lwm2m-settings)。

## 在线状态保证 {#what-presence-guarantees}

每个设备携带**在线状态来源**，为 `INFERRED` 或 `ASSERTED`。相关约束比表面看起来更严格。

**只有来源能交还设备。** 权威传输首次代表设备发声时，设备变为 ASSERTED。超时、数据事件或静默都不会使其回到 INFERRED。唯一方法是**降级**：由*来源*声明不再代表设备，而不是声明设备状态。参见[恢复推断在线状态](#demoting-a-device)。之前通过 Sparkplug 或 LwM2M 上报、现在改用普通 MQTT 的设备，会保留权威来源，并继续豁免不活跃清扫。

**顺序由平台生成的会话标识决定，不使用设备提供的值。** 平台为每组连接/断开事件盖上自行生成的会话标记。Sparkplug birth/death 序列号仅用于匹配对应的出生与死亡，不比较大小，因为会回绕。LwM2M 注册 ID 也不作为会话身份。如果 Sparkplug 节点在 birth 中省略了 `bdSeq`，旧会话迟到的节点死亡消息就可能断开当前会话。

Sparkplug 和 LwM2M 使用各自适配器的时钟生成标记。原生 MQTT 使用接受连接的消息代理节点的时钟。多节点集群中，新会话标记**不保证**大于前一次；时钟落后的节点可能生成更小值。平台会协调这种情况，而不是假设不会发生。发现存活设备实际会话标记小于存储标记时，将记录改为实际会话，使后续断开仍能识别。

**设备不能自行声明权威在线状态。** 普通设备载荷路径提交的连接/断开事件会直接拒绝，不是仅忽略。只有传输服务本身产出它们。ASSERTED 设备豁免不活跃清扫，允许设备自行声明在线就可能使它永久保持在线。

**推断超时固定十分钟，不可调整。** 无权威传输的设备静默十分钟后被清扫为离线，每分钟复查。目前没有逐设备覆盖或配置项。降级设备也重新受该超时约束，这正是降级的主要作用。

## 设备卡在在线状态 {#a-device-that-reads-online-and-is-not}

依赖在线状态向人发送告警前，应先了解该失效方式。

**不活跃清扫会跳过 ASSERTED 设备。** 这类设备即使静默也可能仍然在线。每种传输检测断开的方式不同，你可以分别调整检查时间：

1. **设备自己的传输产生新信号，或设备未能回答的询问。** DeviceChain 自身 MQTT 代理声明的设备无需主动操作：修复轮次定期比较代理活动连接与平台状态并纠正差异，参见[设备在线状态](../concepts/device-presence.md)。Sparkplug 设备同样如此：已连接的主机定期要求每个带有已静默 ASSERTED 设备的节点重新宣告，并将未回答的设备标记离线。LwM2M 设备在注册有效期结束后又过了 30 秒宽限期仍未刷新时标记离线。
2. **[降级](#demoting-a-device)。** 当来源已经消失，永远不会再发送信号时，应使用此方式。三个权威传输都适用。

设备断开却没有发出通知时，平台怎样发现：

- **Sparkplug 死亡证书丢失。** 代理不投递节点 DEATH 时，设备持续在线直到下次存活探测。探测在主机连接代理时运行，之后在会话持续期间每隔 `presence.probeSeconds`（默认三十分钟）运行一次。每次周期探测要求上一个间隔内没有任何产出的每个 ASSERTED 设备所属节点 rebirth，等待 `presence.probeWindowSeconds`（默认十秒），然后将仍无产出的设备标记离线。设备消息也计入所属节点。最近有消息的设备不参与超时判定，但同一节点上的其他设备静默时，整个节点仍可能被要求 rebirth。静默死亡因此会在约两个间隔内被发现（默认约一小时），依据的是证据（已询问、无回答）而非静默。观察 `presence_probes_total{trigger="periodic"}`：已连接主机上它必须上升；平线表示探测未运行。

  **探测在安静的设备群上有开销。** Sparkplug 按例外上报，健康设备完全可能数小时不发任何消息。此时其节点每隔一个间隔就会被要求 rebirth：节点重新发送自身及所有设备的全部指标值，这些值作为读数存储（birth 不计入租户接入上限），且每个设备记录一次新的连接。节点不会被同时询问：间隔被切分为至少两个应答窗口长的时段，每个节点始终在同一时段被询问（由其分组与节点 ID 决定），因此安静设备群的 rebirth 分散在整个间隔内到达。每个时段仍会为自己的节点等待完整窗口，再开始下一个时段。如果开销对你的设备群仍然过多，请调大 `presence.probeSeconds`；检测上限随之增大。节点重新宣告某个设备若超过应答窗口，该设备会被标记离线，直到其 birth 到达，到达后会自动恢复在线；对慢速链路上的大型节点，请调大 `presence.probeWindowSeconds`。
- **节点重新宣告。** 新会话替换在线会话时，主机会为旧会话的每个子设备发送断开事件。子设备重新宣告后才恢复在线。
- **LwM2M 注册过长。** 服务器将设备请求的注册有效期限制在 `maxLifetimeSeconds` 以内，并额外留出 30 秒宽限期。每次交接时，恢复的设备都按上限加 30 秒重新计时。默认是**一天零 30 秒**，上限设为 3600 时是一小时零 30 秒。请将上限设为至少与你的设备请求的最长有效期相同。
- **权威传输被移除。** 停用设备使用的 Sparkplug 来源或 LwM2M 凭据后，不再有任何来源发声，也不会为不再配置的来源运行探测。设备停留在最后权威状态，直到有人[释放它](#demoting-a-device)。该操作正是为此设计，因为消失的来源不再通知平台。

三个设置分别是：平台代理的 `brokerPresence.reconcileSeconds`、Sparkplug 的 `presence.probeSeconds`、LwM2M 的 `maxLifetimeSeconds`。第一个默认五分钟，第二个默认三十分钟，因为询问 Sparkplug 节点需要一次完整 rebirth；第三个默认将注册有效期限制为一天，另加 30 秒宽限期。如果在线状态对运维至关重要，请将连接信号与基于超时的[数据缺失规则](../concepts/event-processing.md)配对；它按静默触发，不受在线状态显示影响。

### 恢复推断在线状态 {#demoting-a-device}

**降级**是从 `ASSERTED` 回到 `INFERRED` 的唯一转换。这是来源释放管理权，不是描述设备本身，不声明连接状态。设备是否在线、最近连接、最近断开和最近上报时间都保持原样。

改变的是哪些机制可以纠正状态。ASSERTED 设备抑制平台两种修复机制；释放后交还给它们，同时修复两种冻结：

- **冻结在线。** 重新进入不活跃清扫，在真实最近活动十分钟后标记离线。
- **冻结离线。** 指令不再被暂扣。暂扣条件是设备为 ASSERTED *且*非活动，因此 INFERRED 设备可以派发指令。定期复查暂扣集合的轮次会在几分钟内释放积压，下次读数使设备重新显示在线。应及时修复，因为暂扣指令计入[每租户上限](../concepts/commands.md#held-command-ceiling)，来源离去导致离线卡住的设备，最终可能使同租户健康设备也无法入队。

降级有两条路径：来源释放自己的设备，或运营方手动释放这些设备。

#### 来源关闭时自动释放 {#a-source-releases-its-own-devices-when-it-is-switched-off}

消息代理声明的 MQTT 在线状态依赖*在线状态监听连接*：`event-sources` 连接代理系统账户，接收连接与断开通知。监听因以下原因无法启动时，`event-sources` 遍历仍被其声明为 ASSERTED 的设备并释放：

- 被**明确禁用**；
- **缺少 NATS 系统账户凭据**；
- **监听无法连接消息代理的系统账户**。

这是六种启动失败原因中的三种，划分有明确依据。前两种属于配置；实例所有副本读取相同值并得出相同结论，所以释放代表实例，而不是单个副本猜测。

监听最多等待 30 秒来连接 NATS 系统账户。如果代理拒绝凭据等原因导致连接关闭，等待会提前结束。**释放设备时，MQTT 设备可能仍然连着代理。**

三者中只有第三项可能在 Pod 运行期间改变，所以只有它持续复查。每次释放轮次都先重新连接系统账户，包括第一轮。**成功连接系统账户时，本轮不释放任何设备**：服务退出并重启 Pod。替代实例正常连接并运行监听。因此代理恢复表现为 Pod 重启，而不是设备群被释放。如果不复查，释放会按协调间隔持续遍历*当前* ASSERTED 设备；其他副本持续声明时，两者会无限轮流修改每一行，中间不活跃清扫可能将已连接但安静的设备标记离线。

以下情况**不释放**：

- 已成功连接代理，但订阅失败。这只是该副本的问题，其他副本可能正常接收通知。
- 实例根本没有监听可运行的两种原因：没有指向平台代理的来源，或没有服务间配置。

六种原因都会设置 `presence_tap_off{reason}`，可据此判断具体情况。

监听运行后，如果代理永久关闭连接，服务应重启，而不是关闭监听。如果代理不再接受系统账户凭据，各 `event-sources` Pod 会在大致同一时刻健康检查失败，由 Kubernetes 重启。重启期间 HTTP 接入不可用，MQTT 遥测在代理中等待。每个重启 Pod 使用挂载凭据连接；仍被拒绝时，监听以 `broker_unreachable` 原因关闭，并执行上述释放。

依赖自动释放前，应了解三点：

- **每个副本在首轮前随机等待不到 30 秒。** 缺少凭据或无法连接系统账户时，可能还在初始化，因此再等两分钟。明确设置 `enabled: false` 时只需随机等待。系统账户无法连接时会**复查**（见上文）。更改配置中的凭据会滚动更新 Pod。
- **需要自己的网关来源和服务间配置**，分别提供发布身份，以及枚举租户、读取投影的方法。缺少它们时完全不运行，会记录日志并指向手动释放，此时手动操作是唯一方法。
- **每个副本每秒最多释放 25 台设备。** 已释放的设备退出集合，中断后可继续处理。`presence_still_asserted` 显示上次完整轮次开始时的数量。请在下一轮查看降幅。

Sparkplug 和 LwM2M 设备不会自动释放。这些来源消失是因为运营方移除了它们，不是标志改变，因此应由运营方释放。

#### 手动释放 {#an-operator-releases-them-by-hand}

`dcctl presence demote` 遍历某租户中一个来源的 ASSERTED 设备，并逐一释放：

```bash
dcctl presence demote --tenant acme --source sparkplug:plant-a \
  --email ops@acme.example --password "$DC_PASSWORD" \
  --reason "plant-a gateway decommissioned"
```

| 标志 | |
|---|---|
| `--tenant` | 必填。一次降级仅作用于一个租户。 |
| `--email` / `--password` | 必填。要释放设备，请使用拥有 `state:demote` 权限的租户成员账户或超级用户账户登录。 |
| `--server` | API 调用的实例主机，默认 `localhost`。HTTPS 添加 `--tls`。 |
| `--source` | 必填，绝不推断，因为影响范围是整个事件来源。按设备状态报告的精确值填写：MQTT 和 HTTP 使用来源配置 ID（`mqtt1`、`http1`），Sparkplug 使用 `sparkplug:{hostId}`，LwM2M 使用 `lwm2m`。 |
| `--device` | 可重复。在该来源*内部*限定设备；省略则释放整个来源。 |
| `--reason` | 必填。写入本次运行产生的每个事件，是设备群在线状态写入的唯一记录。 |
| `--page` | 每次调用的设备数，默认 `200`。 |
| `--dry-run` | 统计匹配设备数，最多列出 20 个令牌，不释放设备。实际执行时会跳过缺少在线状态时间或时间不早于当前时间的设备。 |
| `--yes` | 跳过实际运行的确认提示。没有终端可确认时，除非指定该项，否则拒绝实际运行。 |

首页没有匹配设备时，**命令会发出警告并成功退出**。请先核对 `--source` 的拼写，再判断是否已完成。无人使用的来源也不会匹配任何设备。

API 中的等效操作是 `device-state` 的 `demoteAssertedPresence` mutation，需要 `state:demote` 权限。这是写权限，不包含在所有成员默认获得的只读基线中。初始 `tenant-admin` 角色具有所有租户权限，因此包含该项；其他需要的角色应明确授予。

#### 释放计量 {#a-release-is-metered-like-any-other-presence-event}

自动释放与连接、断开一样，受每租户[接入上限](../concepts/governance.md)约束。释放被拒绝时，`presence_events_refused_total` 增加，设备保持 ASSERTED，下一轮会重试。手动降级直接写入入站流，跳过这项检查。

## 两种传输的租户归属 {#tenancy-on-both-transports}

**两种传输都由连接确定租户，不读取设备提供的内容来决定。** 这是该部分最强的隔离性质。

- **Sparkplug。** 每条消息归属于它所到达的**消息代理连接**配置的租户。主题中的 group ID 是客户标签，不全局唯一，任何发布者都可设置，因此不用于确定租户。配置拒绝同一代理端点对应两个租户，否则 group ID 就会成为唯一隔离依据。
- **LwM2M。** 设备由握手时提供的**已认证的 DTLS 预共享密钥身份或客户端证书指纹**绑定租户。设备注册载荷中自报的端点名不用于身份。未预配身份握手失败，拒绝响应不回显身份，防止探测者比较错误来枚举有效凭据。

:::caution Sparkplug 设备认证位于消息代理层
`deviceAuthMode: required` 下，两种传输都提供可信设备身份，无需第二份逐事件凭据。LwM2M 身份绑定 PSK 身份或客户端证书，因此逐设备认证；Sparkplug 身份来自主题，因此强制设备认证*不能*阻止发布者在**同一租户内**冒充另一设备。参见 [Sparkplug 设备认证](#device-authentication-on-sparkplug)。
:::

### Sparkplug 设备认证 {#device-authentication-on-sparkplug}

两种传输都将流量标记为经过传输认证，因此平台在 `deviceAuthMode: required` 下无需逐事件凭据即可信任设备身份。LwM2M 设备各自使用 PSK 身份或客户端证书进行认证。

Sparkplug 身份从主题推导，认证粒度只到**消息代理连接**。启用强制设备认证，*不能*阻止租户代理上的发布者以同租户另一设备身份发送。两条路径都阻止跨租户访问。若需要租户内设备身份隔离，应在**自己的消息代理**通过逐客户端凭据和主题权限实施，因为真正的边界在那里。

### 边缘传输的设备标识 {#device-identifiers}

:::danger 别把你为 LwM2M 配置的外部 ID 当作设备令牌
边缘传输上的设备有三个标识，分别承担不同工作。混淆会导致静默失败或错误路由。自动预配设备**没有名称**，控制台也不能按外部 ID 搜索它。预配前请阅读本节。
:::

其中两个看起来像名称，第三个是生成值，因此很容易混淆。

| 标识 | 作用 | Sparkplug | LwM2M |
|---|---|---|---|
| **1. 租户锚点** | 决定数据属于哪个租户，绝不使用消息内容，见上文。 | **消息代理连接**。 | **已认证的 PSK 身份或客户端证书指纹**。 |
| **2. 设备解析键** | 决定*哪台设备*，即设备**外部 ID**，设备不能自行选择。 | 主题的 `group/node[/device]` 字符串，例如 `plant-a/line-3/press-1`。 | **服务配置中 PSK 身份或证书指纹旁边填写的外部 ID**，不是设备发送的端点名（`ep`）。 |
| **3. 设备令牌** | 控制台、API 和每个事件实际使用。外部 ID 已存在时沿用原设备令牌。自动预配新设备时，平台才会**生成**令牌。 | `sp-…`，例如 `sp-plant-a-line-3-press-1-9f2c1a8b4d3e`。 | `lw-…`。 |

LwM2M 的 `ep` 只记日志，其他用途忽略。固件发送 `ep=urn:imei:35…` 的设备不会按它匹配，也不会明确提示。

生成令牌是因为外部 ID 常包含 `/`、`.`、空格或非 ASCII 字符，而令牌不允许这些内容。因此 `plant-a/line-3/press-1` 转为类似 `sp-plant-a-line-3-press-1-9f2c1a8b4d3e` 的值。后缀区分规范化后相同的两个外部 ID。

实际后果是，自动预配设备**完全没有名称**。注册仅携带令牌、外部 ID 和设备类型。控制台设备列表因此在 **Name（名称）** 列中只显示生成的 `sp-…` / `lw-…` 令牌，没有其他易识别名称。

也不能按外部 ID 搜索。控制台设备列表有一个搜索框，匹配名称或 ID（即令牌）；列表没有外部 ID 列。只有你的访问范围不受限时，才会显示 **Provisioning（预配）** 列。API 设备搜索可以按名称或令牌、设备类型、预配配置文件或精确别名过滤，但不支持按外部 ID 搜索。查找设备时：

- **控制台中**搜索令牌的一部分。生成令牌以简化形式包含外部 ID（`plant-a/line-3/press-1` → `sp-plant-a-line-3-press-1-…`），因此搜索 `plant-a-line-3-press-1` 即可找到。
- **API 中**使用 `devicesByExternalId`，接受精确外部 ID 并返回设备。它是精确匹配查找，不支持前缀或子字符串；控制台未调用它，所以仅 API 可用。

设备完全不出现时，先检查第二个标识，再怀疑传输。尤其是 LwM2M，PSK 身份错误会在注册前的 DTLS 握手失败，拒绝响应有意不透露原因。

## LwM2M 运维 {#lwm2m-what-an-operator-must-know}

DeviceChain 默认请求 **SenML-JSON**，从有效数据包中提取有名称的有限数值读数，跳过其他记录。即使设备拒绝 Observe 请求，也可以注册和接收指令。

### 遥测格式（预览） {#telemetry-formats-preview}

在[身份文件](#lwm2m-identities)中，为设备的 PSK 或证书条目添加 `"previewTelemetryFormat"`，取值见下。省略该字段即可沿用默认解码器。

对于已有实例，请先在不含该字段的情况下将所有 `lwm2m-ingest` 副本升级到 v2.3 或更高版本：旧 Pod 可能带着新配置重启并拒绝该字段。然后在第二次升级中提交加入该字段的完整文件，例如 `dcctl upgrade local acme --lwm2m-identities identities.json`。回退到旧版本前，请先删除该字段并重新提交文件。服务重启后，设备必须重新注册。

- `senml-cbor` 在注册和重新连接时请求 SenML-CBOR（112）。
- `senml-json` 请求 SenML-JSON（110），解码限制与 CBOR 预览相同。
- 两种格式都要求 SenML 基础版本为 10（省略 `bver` 或设为 10）。请使用整数或浮点数。解码器不支持 CBOR 十进制小数（标签 4）。格式错误会导致整个数据包被丢弃，`notify_decode_failures_total` 增加一次。响应格式与请求不符时，服务跳过该消息并增加 `notify_unknown_content_format_total`。

启用任一预览选项后，该身份的每个 CoAP 消息体上限为 64 KiB，包括注册和通知。传输层会丢弃过大的分块，发送方可能因此超时。

### 仅支持 LwM2M 1.0 的客户端 {#lwm2m-10-only-clients}

对于支持 OMA TLV 的温度传感器，设置 `"previewTelemetryFormat": "tlv"`。注册和重新连接时，DeviceChain 为温度实例请求 TLV（11542），以浮点数读取传感器值（5700），并记录接收时间。其他实例仍请求 SenML-JSON。此选项在两种情况下都接受 SenML-JSON。请在 `/3303/{instance}/5700` 下检查初始读数和变化后的读数。

设备拒绝 Observe（例如返回 `4.06 Not Acceptable`）、交换失败或仅响应一次时，`observe_establish_refused_total` 会增加。拒绝 Observe 的设备可能不会发送任何通知。

### 观察限制 {#observation-limits}

**观察关系有固定且不可配置的限制。** DeviceChain 仅对固定 IPSO 范围内的对象建立观察，每个对象*实例*一条，每次注册最多 **32 条**。对象允许列表是**构建的固定属性，配置无法扩展**。范围之外的资源不会被观察，任何配置都不能改变。超过每次注册上限时，监控 `observation_overflow_total`。

### 会话回收 {#session-reaping}

**默认不回收会话。** `idleTimeoutSeconds` 默认为 `0`，表示永不回收，适用于始终连接设备。**队列模式**设备群应设置为明显大于预期唤醒间隔。太短会在休眠期间驱逐会话密钥，迫使重新握手，失去 DTLS Connection ID 避免握手的意义。

### 向 `dcctl` 提供 LwM2M 身份 {#lwm2m-identities}

DTLS-PSK 凭据是一对内容：设备出示的身份，以及证明该身份的预共享密钥。`dcctl` 从一个 JSON 文件读取这些凭据对，每一项都绑定到一个租户和一个外部 ID：

```json
[
  {
    "identity": "opaque-handle-1",
    "psk": "<base64 密钥，至少 16 字节>",
    "tenant": "acme",
    "externalId": "plant-a/sensor-1",
    "deviceTypeToken": "sensor",
    "autoRegister": true
  }
]
```

```bash
dcctl bootstrap local acme --lwm2m-identities identities.json
dcctl upgrade   local acme --lwm2m-identities identities.json
```

带该文件的初始化同时会启用 `lwm2m-ingest`；升级则要求该领域已经启用。文件会在任何内容接触集群之前先被检查（密钥过短、缺少租户或外部 ID、`autoRegister` 却没有设备类型、身份重复）。

**密钥保存在哪里。** 密钥绝不是 Helm 值，因此不会出现在 `helm get values` 打印的发布记录中，轮换后的旧密钥也不会留在旧版本记录里。`dcctl` 自己写入名为 `dci-<实例>-lwm2m-identities` 的 Secret，写入发生在发布之前，且不在发布清单内，Pod 将每个密钥投射为该身份的 `pskEnv` 所指定的环境变量。发布中只记录该 Secret 的名称和一个由 Secret 版本派生的标记，密钥变化时该标记会滚动 Pod。

这些身份会**被之后每一次 `dcctl upgrade` 保留**，升级不会从发布中读取任何机密内容。再次收到该文件的运行会替换它们：就地重写 Secret（即轮换）并滚动 Pod。移除必须显式进行：`dcctl upgrade ... --withdraw-lwm2m-identities` 会移除这些身份及其 Secret。对已有身份的实例重新运行 `dcctl bootstrap` 而不提供任何身份，会被拒绝，除非明确给出 `--withdraw-lwm2m-identities`，因为初始化按其参数组合出整个实例，否则会删除每台设备的密钥。同名但并非由 `dcctl` 写入的 Secret 绝不会被触碰。 围绕发布，Secret 分两步变化。发布之前，`dcctl` 只添加或更新密钥，因此新发布引用的每个密钥都已存在，仍在运行的 Pod 也保留着它们启动时的全部密钥。所以，轮换为更少的身份或撤销身份时，发布运行期间旧密钥（或整个 Secret）仍留在原处。只有发布成功之后，`dcctl` 才会移除不再使用的密钥，撤销时则删除该 Secret。如果发布失败，旧密钥仍然存在，再次运行同一条命令即可完成。如果发布成功而最后这一步失败，`dcctl` 会给出警告并指出完成它的命令，然后正常退出；再次运行同一条命令同样可以完成。

:::warning 密钥移出发布之前就已配置的实例
由早期 `dcctl` 构建的实例，其密钥保存在 Helm 发布的值中，以及由 chart 渲染的 Secret `dci-<实例>-lwm2m-psk` 中。用此版本对它执行的第一次 `dcctl upgrade` 会迁移这些密钥：在发布变更**之前**先把密钥复制到新的 Secret，然后再升级；由于旧 Secret 不再出现在清单中，Helm 会将其删除。新的 Pod 使用已存在的新 Secret 启动。仍在运行的 Pod 在其环境中保留着密钥，但仅持续到容器重启为止，因此请在 lwm2m-ingest 可以接受重启时执行升级。

Helm 最多保留十个更早的发布版本记录，这些记录仍然保存着旧的值；`dcctl` 不会改写 Helm 的历史记录。如果这些密钥必须作废，请在升级后轮换：用包含新密钥的文件运行 `dcctl upgrade ... --lwm2m-identities`（并重新配置设备），同时在旧版本记录过期之前，限制谁能读取 `default` 命名空间中的 Secret。`helm rollback` 到迁移之前的版本记录会让旧密钥重新生效，因为它会用该记录中的密钥重新渲染旧 Secret，因此在任何这类回滚之后也要轮换。
:::

### 使用客户端证书的 LwM2M 设备（预览） {#lwm2m-certificates}

LwM2M 设备可以在同一端口上使用其[设备证书](../concepts/device-certificates.md)代替预共享密钥进行认证。需要两项设置：

1. **服务自身的证书。** 在实例的命名空间（`dci-<instance>`）中创建一个 `kubernetes.io/tls` Secret，其中的证书须为设备所信任。其密钥必须是 **ECDSA** 密钥，因为 LwM2M 设备使用的密码套件不接受其他类型。在[调优覆盖文件](./tuning-an-instance.md)中写入该 Secret 的名称。Secret 更新后无需重启即可生效。

   ```yaml
   functionalAreas:
     lwm2m-ingest:
       serverCertificateSecret: lwm2m-tls
   ```

2. **设备。** 在身份文件的条目中，用 `certificateSha256` 代替 `psk`。此时 `identity` 只是你自定的名称，设备不会发送它。

   ```json
   [
     {
       "identity": "sensor-2-cert",
       "certificateSha256": "<客户端证书的 SHA-256，64 位小写十六进制>",
       "tenant": "acme",
       "externalId": "plant-a/sensor-2"
     }
   ]
   ```

   ```bash
   openssl x509 -in device.crt -outform DER | sha256sum
   ```

该条目说明证书属于哪台设备。证书**还**必须在 DeviceChain 中注册到该设备，并隶属于已启用的信任锚。设备注册时以及每次注册 Update 时都会检查：

- 不在文件中的证书，或没有对应私钥的客户端，会在握手时失败。
- 未注册到该设备、已撤销或信任锚已禁用的证书会以 `4.03` 拒绝。如果设备已经连接，其注册会在下一次 Update 时结束。在此之前设备仍可上报。
- 如果无法检查证书，新的注册会被要求重试（`5.03`），已有的注册继续有效。

限制：

- **从早期版本升级实例时：** 请先完成到 v2.1 的升级，再通过第二次 `dcctl upgrade` 添加证书条目。早期版本的 LwM2M Pod 如果在包含 `certificateSha256` 的配置上重启，会拒绝该配置并且无法启动。
- 设备不能通过 LwM2M 登记或续期证书，`autoRegister` 也不适用。续期后，请将新证书加入文件并再次运行升级。更换期间，两个条目可以指向同一台设备。
- 有证书条目但没有服务器证书时，服务不会启动，日志会指出缺少的设置。

### 暴露 LwM2M 端口 {#exposing-the-lwm2m-port}

:::danger 默认没有任何组件将 LwM2M 端口暴露到集群之外
面向设备的 CoAP/DTLS 端口是 **UDP 5684**，**chart 和基础设施模块都不将它暴露到集群外**。按默认安装，真实 LwM2M 设备群无法访问服务。需要自行提供 UDP 路径。
:::

所有服务都仅位于集群内部，没有会话亲和性配置，默认 ingress 控制器只处理 HTTP。

外部暴露明确由运营方决定，**没有随平台发布的实现**。自行提供 UDP 路径，例如 `LoadBalancer` 或 `NodePort` 服务，或外部 UDP 代理，必须确保同一会话的每个报文都到达实际服务的那个 Pod。

### LwM2M 设置 {#lwm2m-settings}

| 设置 | 默认值 | 作用 |
|---|---|---|
| `listen.port` | `5684` | CoAP/DTLS 服务绑定的 UDP 端口。请保持为 `5684`：chart 的 UDP 端口和 Service 不会跟随更改，握手会悄无声息地消失，`--values` 也会拒绝该更改。 |
| `security.connectionIdLength` | `8` | DTLS Connection ID 字节长度。蜂窝或漫游设备群应**保持非零**，使会话在地址变化后存活。`0` 禁用，每次重新绑定都必须握手。 |
| `security.idleTimeoutSeconds` | `0` | 无流量多久后回收会话。`0` 永不回收。队列模式应高于唤醒间隔。 |
| `security.handshakeTimeoutSeconds` | `10` | 单次 DTLS 握手上限，避免停滞握手长期占用资源。 |
| `security.maxSessions` | `100000` | 活动会话表上限。超限握手被拒绝并计数，不静默接受。 |
| `maxLifetimeSeconds` | `86400` | 注册有效期上限，最小可设为 60 秒。**每次交接都会为恢复的设备按上限重新计时。** 两种情况都另加 30 秒宽限期。请将上限设为至少与你的设备请求的最长有效期相同。 |
| `ingestRateLimit.readingsPerSecond` | `1000` | 每租户持续接入上限，按解码读数计数，也在解码前按 Notify 消息计数。未设置或为零时使用默认，不表示无限制；负值在启动时被拒绝。 |
| `ingestRateLimit.burst` | `2000` | 上述限额的突发额度。 |
| `downlink.timeoutSeconds` | `10` | 单次设备指令交换时间上限。到期报告失败，不悬而未决。慢速蜂窝休眠设备可提高。 |
| `downlink.concurrency` | `16` | 跨设备指令并行度。LwM2M 适配器一次只处理同一设备的一条指令。 |

## Sparkplug 运维 {#sparkplug-what-an-operator-must-know}

**每个来源都是独立对外连接。** 来源指定一个消息代理、一个租户和订阅分组。不可达代理使用独立退避循环重试，只影响**该来源**，不影响 Pod 或其他租户来源。监控 `connect_failures_total`。

应依据该指标，而不是 Pod 健康状态判断来源连接。

**一个分组订阅被拒绝，会停止整个来源，直到修复消息代理 ACL。** 来源为全部分组发布一个统一在线/离线状态，不能部分在线。代理可能接受连接却拒绝某分组订阅，通常因为来源凭据无读取权限。此时来源：

1. 不宣告在线；
2. 不接入任何分组；
3. 断开，并使用同一退避循环重试，最大间隔 30 秒。

缺少分组却宣告在线更糟：该组边缘节点会向不存在的订阅刷新缓冲数据，随后来源因静默而将设备标记断开。断开前，来源自行发布离线状态，因为正常断开不触发遗嘱。因此代理已存储却未确认的在线宣告会被替换，不会残留。监控 **`subscribe_failures_total`**：任何增长都表示某来源停机，日志会列出被拒绝分组。

**主机只会对可恢复的注册错误重试。** 例如，设备类型尚不存在或注册服务不可用时，主机会通过 `NCMD` 的 `Node Control/Rebirth` 要求节点重新发送 BIRTH。每个来源最多跟踪 1,024 个节点。**请查看错误日志**，找出被永久拒绝或超出跟踪上限的节点。修复原因后，请让这些节点重新发送 BIRTH。监控 **`birth_recovery_pending`**。如果日志提示设备类型不存在，请创建该类型，让下次 rebirth 能完成注册。节点完成注册或离线后，计数就会减少。

**重新连接由平台处理，不交给 MQTT 客户端库。** 每次重连建立真正全新的会话和时间戳。Sparkplug 要求主机 birth 与 death 证书使用相同时间戳，使边缘节点拒绝旧会话延迟死亡。这也是所有副本共用一个客户端 ID 的原因：代理的重复 ID 接管负责驱逐僵尸主机。

:::caution Sparkplug 路径不限制消息速率或消息总大小
Sparkplug 按租户接入上限计量 DATA 消息中的读数，并丢弃超出部分。不计量消息速率、birth 或 death；消息总大小只受代理限制。参见 [Sparkplug 接入限制](#unbounded-sparkplug-ingest)。
:::

### 向 `dcctl` 提供 Sparkplug 来源 {#sparkplug-sources}

Sparkplug 来源既是连接配置也是凭据，因此 `--values` 覆盖文件会拒绝它。请改为以文件形式交给 `dcctl`，用于 `bootstrap`（同时启用 `sparkplug-ingest` 区域）或 `upgrade`（该区域必须已在运行；`dcctl enable-area` 可启用它）：

```yaml
# sources.yaml
- tenant: acme
  hostId: devicechain
  broker:
    url: ssl://broker.acme.example:8883
    username: devicechain
    password: the-broker-password      # 或 passwordFile: /path/to/file
  groups: [plant-a]
  autoRegister: true
  deviceTypeToken: sparkplug-pump      # 请在来源连接前创建，或参见下面的说明
  commands:
    enabled: true
    hostRole: primary
    writableMetrics: ["Outputs/*"]
```

```bash
dcctl bootstrap local acme --enable-area sparkplug-ingest --sparkplug-source sources.yaml
dcctl upgrade   local acme --sparkplug-source sources.yaml
```

文件在接触集群之前就会被检查（缺少租户、没有主机的代理 URL、未带设备类型的 `autoRegister`、同一代理上的两个租户、未知键）。

**密码存放在哪里。**它从不是 Helm value，因此不在 `helm get values` 打印的 release 记录中，更换后的密码也不会残留在旧修订里。`dcctl` 自己在 release 之前、在其清单之外写入 Secret `dci-<实例>-sparkplug-broker`，Pod 将其投射为来源的 `passwordEnv` 所指名的环境变量。release 只记录该 Secret 的名称和一个按实例加盐、由 Secret 的版本（而非其内容）派生的标记，密码变化时该标记会让 Pod 滚动。`dcctl` 既不打印密码，也不打印文件内容。若想让密码不出现在交给 `dcctl` 的文件中，请使用 `passwordFile: /path`（只读取一次），或自己管理 Secret，并在 broker 块中写 `passwordSecretRef: {name: my-secret, key: password}`；此时 `dcctl` 既不读取也不写入它。

来源**会被之后的每次 `dcctl upgrade` 保留**（升级不会从 release 中读取任何机密），再次提供文件的运行会替换它们；更换密码会就地替换 Secret 并滚动 Pod。撤销必须显式进行：`dcctl upgrade ... --withdraw-sparkplug-sources` 会移除来源和 Secret。对已有来源的实例重新运行 `dcctl bootstrap` 而不提供任何来源，会被拒绝，直到你传入 `--sparkplug-source` 或 `--withdraw-sparkplug-sources`。这些键与下文所述 chart 的 `sources` 列表相同。 围绕发布，Secret 分两步变化。发布之前，`dcctl` 只添加或更新密码，因此新发布引用的每个密码都已存在，仍在运行的 Pod 也保留着它们启动时的全部密码。所以，某个来源不再带有密码或撤销来源时，发布运行期间旧密码（或整个 Secret）仍留在原处。只有发布成功之后，`dcctl` 才会移除不再使用的密码，撤销时则删除该 Secret。如果发布失败，旧密码仍然存在，再次运行同一条命令即可完成。如果发布成功而最后这一步失败，`dcctl` 会给出警告并指出完成它的命令，然后正常退出；再次运行同一条命令同样可以完成。

:::note 尚不存在的设备类型
节点以来源的 `deviceTypeToken` 注册。如果设备类型在来源连接之后才创建，平台会请求未能注册的节点重新 BIRTH，直到它们注册成功；参见[先于设备类型出生的节点](../concepts/sparkplug.md#birth-recovery)。
:::

### Sparkplug 命令 {#sparkplug-commands}

[Sparkplug 命令](../concepts/sparkplug.md#commands)所述的命令下行通道**需要主动启用，默认关闭**。它按来源配置：写在交给 `dcctl` 的文件的 `commands` 块中（见[上文](#sparkplug-sources)）；如果你自己管理 Helm release，则写在 chart 的 `functionalAreas.sparkplug-ingest.config.sources` values 中，如下所示。

```yaml
functionalAreas:
  sparkplug-ingest:
    config:
      sources:
        - tenant: acme
          hostId: devicechain
          broker:
            url: ssl://broker.acme.example:8883
            username: devicechain
            passwordEnv: SPARKPLUG_ACME_PW
          groups: [plant-a]
          commands:
            enabled: true
            hostRole: primary            # 必填：primary 或 secondary
            writableMetrics:             # 为空（默认）则不允许任何写入
              - "Outputs/*"
            allowReboot: false
```

| 设置 | 默认值 | 含义 |
| --- | --- | --- |
| `enabled` | `false` | 为该来源启用下行通道 |
| `hostRole` | 无，必填 | `primary` 或 `secondary`，参见[主主机与次主机](../concepts/sparkplug.md#primary-and-secondary-host) |
| `writableMetrics` | 空 | `sparkplug.write` 可以针对的指标：精确名称，或以 `/*` 结尾的前缀。为空表示**不允许**任何写入。`bdSeq` 以及 `Node Control/`、`Device Control/` 指标不能列入 |
| `allowReboot` | `false` | 允许 `sparkplug.reboot` 到达该来源的节点 |
| `confirmWindowSeconds` | `120` | 写入后等待上报的时间（5 到 900）。链路较慢的节点请调大 |
| `rebootWindowSeconds` | `600` | 重启后等待节点新 birth 的时间，也是同一节点两次重启之间的最短间隔（30 到 3600） |
| `clockSkewSeconds` | `30` | 节点自身时间戳可以早于发布时间多少仍算有效（1 到 300 秒）。写 0 使用默认值 30。 |
| `publishPerSecond`、`burst` | `50`、`200` | 每个来源的持续发送速率和突发上限。默认可立即发送 200 条命令，之后每秒补充 50 条额度。 |

服务在启动时强制执行下列规则，出错时会带着消息停止，而不是发出非预期的内容：

- **每个代理一个来源。**启用命令的来源必须是其代理端点上唯一的 Sparkplug 来源，这样节点绝不会被重复下发。请把各分组合并到一个来源。
- 启用命令时**必须提供 `hostRole`**。
- **必须部署 `command-delivery`。**chart 会根据来源自行设置 command-delivery 的 `sparkplugCommands`，当来源启用命令而 `command-delivery` 未启用，或集群内 `command-delivery` 地址为空时，渲染会失败。该设置不能手动设置。

应用设置并滚动重启之后，在设备配置文件上声明这些命令（控制台的**添加 Sparkplug 标准命令**）并发布。发往未启用命令的来源的命令会立即以未投递失败。

#### 代理 ACL {#sparkplug-commands-acl}

除了已有的读取权限和发布 `STATE` 的权限外，来源的凭据还需要**发布**命令的权限。对 Mosquitto，在 ACL 文件中为来源的 `username` 及其分组设置：

```
user devicechain
topic read spBv1.0/plant-a/#
topic write spBv1.0/STATE/devicechain
topic write spBv1.0/plant-a/NCMD/+
topic write spBv1.0/plant-a/DCMD/+/+
```

其他代理用各自的语法表达同一条规则：允许在 `spBv1.0/<group>/NCMD/<node>` 和 `spBv1.0/<group>/DCMD/<node>/<device>` 上发布。静默丢弃被拒绝发布的代理会使命令停在 `TIMEOUT`；在发布被拒绝时断开客户端的代理会打开断路器，触发 `SparkplugCommandBreakerOpen`。如果所有命令都以未确认结束，会触发 `SparkplugCommandsUnconfirmed`，首先应检查凭据的发布权限。

### Sparkplug 接入限制 {#unbounded-sparkplug-ingest}

**读数消耗租户接入限额。** NDATA 或 DDATA 中每个数值指标算一个读数，使用与其他设备传输相同的按读数计量的租户上限（参见[默认允许量](../concepts/governance.md#ingest-default)）。每条消息在存储前按读数扣减一次接入额度，处理器内部重试不重复扣减。超限读数丢弃并计入 `ingest_samples_shed_total`。clean-session 主机没有代理重投递，因此丢弃即丢失，与其他传输超限读数相同。

| 设置 | 默认值 | 作用 |
|---|---|---|
| `ingestRateLimit.readingsPerSecond` | `1000` | 每租户持续接入上限，按读数计量，租户层级可覆盖。未设置或为零时使用默认，不表示无限制；负值在启动时被拒绝。 |
| `ingestRateLimit.burst` | `2000` | 上述限额的突发额度，单位读数。 |

**未计量的内容。** 主机必须观察每条消息以保持会话正确，因此不计量消息速率。birth 的指标值也不消耗接入额度：Sparkplug 按变化上报，变化缓慢的指标只在 birth 中出现；重连或故障切换后的 rebirth 会一次重发所有节点指标。birth 改由会话限制，每个 birth 序列一次，请求 rebirth 使用退避。birth/death 声明的在线状态转换也不计量。失控边缘节点仍可按代理投递速度持续发送，应在代理或订阅分组范围上限制。

**平台施加背压时也丢弃读数。** 平台拒绝新事件期间（参见[接入链路背压](./observability.md#ingest-backpressure)），消息中尚未存储的读数立即丢弃，不进行处理器内部重试，计入 `ingest_failures_total`。包括不受限额丢弃的 birth 指标值；缓慢变化指标这样丢失后，要等下次变化或节点 rebirth 才恢复。birth/death 的连接和断开转换仍接受。

**发布按窗口进行，窗口限制在途消息数。** 每个连接按顺序逐条读取消息，因为主机必须看到每条消息才能保持会话正确。它不会等平台存储完一条消息再读下一条，而是保持一个“窗口”：同时有多条消息等待平台代理确认。以前它要逐条等待，因此一个连接最多每次确认处理一条消息，在有复制的代理上（一次确认约 11 毫秒）约为每秒 88 条，而所有 Sparkplug 来源都运行在唯一的主 Pod 上。发布失败会重试，最多共三次，间隔半秒；之后消息被丢弃，并计入 `ingest_failures_total`，与以往一样。停止或把主角色交给其他实例时，会先等待在途消息存储完成（最多 8 秒），再释放租约。

| 设置 | 默认值 | 作用 |
|---|---|---|
| `ingest.publishWindow` | `32` | 一个 Sparkplug 连接同时等待平台代理确认的消息数，范围 1 到 1024。超出范围或显式写 0，服务启动时即停止，不会被调整。发布速度不会超过该数值除以一次确认耗时（窗口为 32 时，每个连接约每秒 2,800 条）。固定设置，启动时读取，对所有来源相同。**Pod 突然停止时，发布窗口和重试队列中的消息都可能丢失。**主机是 clean-session 客户端，一取走消息就向你的代理确认，而代理不会向已重启的主机重新投递，因此突然停止的 Pod 会丢失已取走但尚未存储的消息：每个连接最多一个窗口的在途消息，另加等待重试的消息。默认窗口下，重试队列通常最多有 32 条消息，但**无论窗口多大，队列都能容纳 2,048 条**。新的主实例通过 rebirth 恢复各节点的在线状态和指标当前值，但不会恢复期间丢失的读数。边缘节点的存储转发覆盖主机离线的时段，不覆盖已经投递给随后崩溃的主机的消息。可观察 `devicechain_<area>_jetstream_publish_window_full_seconds_total{suffix="inbound-events", writer="sparkplug"}`：速率接近 1 表示窗口是发布的瓶颈。 |
| `presence.probeSeconds` | `1800` | 已连接主机重新检查其 ASSERTED 设备存活的间隔。每个间隔一次，平台认为已连接、但上一个间隔内没有任何产出的每个设备所属节点都会被要求 rebirth；应答窗口（`presence.probeWindowSeconds`）后仍静默的设备标记离线。节点分散在整个间隔内，各自在固定位置被询问，而不是同时询问。只对静默设备判定超时。设备的消息也计入所属节点，但只要有一台设备静默，就会触发该节点所有设备的 rebirth。每次询问都会让该节点重新发送全部指标值，并为其每个设备记录一次新的连接；参见[设备卡在在线状态](#a-device-that-reads-online-and-is-not)中关于开销的说明。这正是捕获代理从未投递的死亡证书（主机保持连接时）的机制；参见[设备卡在在线状态](#a-device-that-reads-online-and-is-not)。未设置或 0 表示 1800。写入低于 60 的值会在启动时停止服务，不会被调整。没有关闭开关：对周期性 rebirth 代价高的设备群应将其设长。固定设置，启动时读取，对所有来源相同。 |
| `presence.probeWindowSeconds` | `10` | 探测要求节点 rebirth 后，等待其自身及每个设备 birth 应答的时长，超时后将未收到消息的设备标记离线。连接时运行的探测同样适用。比该值更慢的节点，其设备会被标记离线，直到 birth 到达后自动恢复在线，因此慢速链路上的大型节点应调大此值。未设置或 0 表示 10。写入低于 5 的值，或不小于 `presence.probeSeconds` 的值，会在启动时停止服务，不会被调整。固定设置，启动时读取，对所有来源相同。 |

**单事件读数限制通过拆分执行。** 此路径的[每事件读数上限](../guides/connecting-a-device.md#how-much-one-message-may-carry)拆分消息，而不是拒绝。包含数千指标的 DDATA 可能拆成多个事件。每个已解析出名称且获准接入的数值读数都会单独写入一行、更新一次状态，并在所有租户共享的检测引擎上进行一次规则评估。拆分限制单个事件，限额限制每秒读数。单条消息同样有上限：16,384 个指标。超过上限的消息不存储任何读数，其指标计入 `samples_skipped_total{reason="oversize"}`，服务记录一条指明主题的警告日志。该消息仍计入会话，因此超过上限的 birth 仍会连接节点并声明其别名，节点之后的 DATA 照常读取。应在边缘节点限制每次发布指标数。

[租户生命周期门控](./tenant-deletion.md)仍适用。删除中租户流量与其他路径一样拒绝，计入 `tenant_deleted_dropped_total`。

### 未知身份 {#unknown-identities}

**如何处理未知身份由配置决定。** 启用自动注册时，无对应设备的 Sparkplug 身份会创建设备；关闭时丢弃遥测，并计入 `unknown_device_dropped_total`。边缘节点正在发布却没有数据显示时，检查该指标。

## 边缘代理 {#the-edge-agent}

边缘代理**不是第四条接入路径**。它运行在现场，为本地设备提供普通 MQTT 端点，将发布内容缓冲到本地磁盘，再以[网关](#gateway-identity)身份发布到云端：它是一台有自己身份的普通设备，平台只允许它代表你分配给它的设备发言。平台端没有专门针对代理的服务，云服务接收它的事件也不需要任何设置。云服务确实有一些针对代理的功能：[**边缘代理**页面](#agent-status)（预览），以及经网关下发配置（预览）。后者默认关闭。要使用它，先开启 chart 值 `gatewayConfigPreview.enabled`，再在代理的配置中设置 `childConfiguration`。然后重启代理。分配给它的每台设备先在代理上订阅自己的 `device-desired` 主题，再在 `device-reports` 上发送 `sync`，详见[配置下发主题](../guides/connecting-a-device.md#reserved-device-topics)。

**它不是 chart 功能领域。** 不出现在领域列表或部署配置中，不能像服务一样启用。它作为静态二进制和容器镜像发布，由你自行部署，例如现场网关 systemd 单元、容器或边缘手写 Kubernetes 清单。

**每个 [GitHub 发布版本](https://github.com/devicechain-io/devicechain/releases)都附带这些二进制文件**，文件名为 `dc-edge-agent_<version>_<os>_<arch>.tar.gz`，提供 Linux 和 macOS 的 `amd64` 与 `arm64` 版本。其 SHA-256 摘要位于同一发布版本的 `dc-edge-agent_checksums.txt` 中，在 Linux 上可用 `sha256sum --ignore-missing -c dc-edge-agent_checksums.txt` 校验下载的文件。Linux 是边缘部署目标；macOS 版本用于在工作站上试用代理。不提供 Windows 版本。

### 网关身份 {#gateway-identity}

代理是一个**网关**：平台上的一台普通设备，代表其他设备发言。它以自己的身份登录，使用自己的设备凭据，并在自己的命名空间 `{instanceId}/{tenant}/gateways/{gateway}/devices/{device}/events` 中发布每台本地设备的事件（参见[网关命名空间](../reference/device-protocol.md#gateway-namespace)）。平台只接受**分配给该网关**的设备的事件。这是唯一的上行模式。

**设置方法：**

1. 创建网关设备（任意设备类型），并为它创建一个 `MQTT_BASIC` [凭据](../guides/device-credentials.md)。设备令牌就是代理的 `uplink.gatewayToken`。凭据 id 以 `{tenant}:{credentialId}` 的形式填入 `uplink.username`，其密钥放入 `uplink.passwordEnv` 所指的环境变量。
2. 创建现场所代表的设备，并把每台设备分配给该网关，可使用 `assignDeviceGateway`，或在创建时指定 `gatewayToken`。一台设备最多有一个网关，网关本身不能再有网关。分配需要与管理设备凭据相同的权限。
3. 启动代理。本地设备继续向它发布各自的主题，无需改动。

代理使用上面的 `MQTT_BASIC` 凭据登录。它目前还没有客户端证书设置，所以网关现在还不能通过[证书](../concepts/device-certificates.md)认证。

分配在该设备的下一个事件生效，数秒内完成，无需重连。清除分配同样如此，网关的其他设备不受影响。停用网关或吊销其凭据会结束它的会话。

**代理在上行方向做什么：**

- 它使用网关设备的普通 MQTT 客户端 id 连接，因此消息代理像对待任何设备一样断言网关自身的在线状态。没有按代理区分的客户端 id：两个代理使用同一台网关设备会互相抢占会话。
- 它只用子设备令牌构造每个上行主题，因此无法在自己的命名空间之外发布。消息代理无法拒绝超出授权的发布（MQTT 3.1.1 没有这种机制），而是确认后丢弃。无法构造这样的主题，正是消除这一故障的办法。
- 它只捕获所配置租户的设备事件。指向其他租户的发布会计入 `tenant_mismatched_total`，且从不缓冲。
- 转发前，它会从事件正文中移除 `credentialType`、`credentialId` 和 `credentialSecret`，并计入 `body_credentials_stripped_total`。在经消息代理认证的主题上，平台会拒绝携带其中任何一项的事件。请修改设备，使其不再发送。
- 它最多保持 **64 个发布在途**，并按各自的确认逐个确认缓冲事件。如果每发一条都等待确认再发下一条，每次往返只能发一个事件，50 ms 时约每秒 20 个，繁忙的现场在中断后永远追不上。重放的事件保留首次存储的时间，云端仍会合并重复项。
- 每次连接时，它都会订阅网关的通知主题。如果消息代理拒绝该订阅，上行保持断开，日志会说明原因。

**事件被拒绝时。** 对于未分配给该网关或不存在的设备的事件，平台会拒绝。它把事件连同载荷记录到 `failed-events` 流，原因为 `NotGatewayChild`，计入 `resolve_not_gateway_child_total`，并向网关发送一条*通知*。消息代理已经确认了该发布，因此没有别的途径能告诉代理。收到通知时，代理会记录一条指明设备的警告（每台设备每 30 秒最多一条），计入 `refused_total{reason="not_gateway_child"}`，如果仍保留载荷，还会把事件写入存储目录中的 `refused-events.jsonl`。该文件仅对代理的用户可访问，每行一个 JSON 对象，达到 16 MiB 时轮转一次。

有三点限制。通知是尽力而为的：发送时离线的网关收不到它，因此可以依赖的是平台的记录和计数器。代理只保留所转发内容的一份有限副本（最近 8192 个事件，且最多 16 MiB）用来匹配通知，因此副本被淘汰后才到达的通知会计入 `refused_unmatched_total` 并记录日志，但不会保留。该文件保存的是转发时的载荷，凭据已被移除。修正分配后恢复被拒绝的事件需要手动重放。

代理还会在不发送的情况下拒绝平台只可能拒绝的事件：本地设备使用了网关自己的令牌（`reason="gateway_self"`），或使用了平台无法存储的令牌（`reason="invalid_device_token"`）。它们被写入同一个文件。

:::warning 在把代理切换到网关上行之前，先升级平台
先完成平台升级：每个 `event-sources` 和 `device-management` 副本，以及消息代理的授权。开启 `infrastructure.nats.mqttFailClosed` 时，较旧的 `event-sources` 会确认无法归属的网关消息并丢弃它们，于是代理看到成功，而实际上什么都没有存储。消息代理尚未升级的代理无法订阅其通知，也不会报告上行已连接（`uplink_connected` 保持为 0）。
:::

**网关的可信范围。** 网关代表分配给它的设备发言。被攻陷的网关只能伪造分配给它的设备的事件，并且只在它被停用或其凭据被吊销之前有效。它所称事件来自*哪个本地客户端*，其可信度只取决于现场本地认证的强度。

### 发往代理后设备的命令 {#agent-commands}

:::note 预览
通过边缘代理发送命令在此版本中为[预览](./versioning-policy.md)功能。
:::

向代理后的设备发送命令，与向其他设备发送完全相同。平台找到该设备所分配的网关并把命令发到那里；代理在设备平常的命令主题上把命令交给设备，设备的应答沿同一路径返回。设备无需任何改动。

在代理配置中用 `commands.enabled` 开启，并把设备分配给网关。平台升级后命令才会开始：在较旧的平台上，代理会记录自己不能监听命令，继续发送事件，并在下次连接时再次请求。

只有在代理报告自己接收命令之后，平台才会使用该网关。如果 `commands.enabled` 关闭，或代理早于 v2.1，则不会有任何命令经过网关，命令按设备没有网关的情况处理。开启了 `commands.enabled` 的代理，在其[状态报告](#agent-status)关闭时不会启动。关闭命令时请保持报告开启，以便平台得知。**边缘代理**页面会显示哪些代理接收命令。

设备与平台消息代理有活动会话、主动拉取命令，或已知来源为 Sparkplug、LwM2M 或集成时，继续通过自己的通道接收命令。其他设备在所分配的网关已启用且代理上报了命令存储后，可通过该网关接收命令。

命令会经历什么：

| 情形 | 你看到的结果 |
| --- | --- |
| 代理离线 | 命令等待，代理恢复后发出。如果先过期，则以 `EXPIRED` 结束，从未到达设备。 |
| 代理已收到，但设备尚未监听 | 代理把命令保存在磁盘上，直到命令过期或达到 `commands.maxAgeSeconds`，以较早者为准。之后不再交付。代理会报告这一点，命令以 `FAILED` 结束，结果为 `NOT_DELIVERED`。如果命令自身先过期，则可能以 `TIMEOUT` 结束。设备在最初约十分钟内订阅其命令主题时，大约两分钟内会收到命令。之后可能需要长达一小时，命令可能在此之前过期。设备离线但与代理保持持久会话时，视为正在监听。 |
| 设备在上行断开时应答 | 代理把应答在磁盘上至少保存一天，重新连接后发送。如果链路断开更久，或应答空间已满，最早的应答会被删除，这些命令即使设备已应答也可能以 `TIMEOUT` 结束。 |
| 设备已收到但始终不应答 | 命令以 `TIMEOUT` 结束：设备可能已经执行。 |
| 发送命令时链路中断 | 平台无法知道代理是否已收到。命令保持 `SENT` 并会再次发送。如果到截止时间仍无应答，则以 `TIMEOUT` 结束，结果为 `UNKNOWN`。它绝不会显示为未交付。 |
| 主机在持有命令时重启或断开链路 | 代理会等平台再次发送该命令后才交付。如果现场离线，则要等链路恢复。如果截止时间先到，命令不会交付。 |
| 该令牌背后的设备在此期间被更换 | 新设备不会收到旧设备的命令。 |

每条命令只结束一次，代理最多把它交给设备一次。如果两分钟后平台仍未收到应答，或代理重新连接时，平台会把同一条命令再次发给代理，最长持续 7 天。已经交付过该命令的代理不会再次交付，而是重发它保存的应答。代理会记住命令 14 天。

:::warning 更换设备主机
命令属于它所发往的主机的存储。新主机，或丢失了存储的主机，拥有新的存储，不会得到旧主机的命令。这些命令以 `TIMEOUT` 结束，结果为 `UNKNOWN`，因为旧主机可能已经交付。请检查设备，如仍需要再重新发送命令。

每个网关身份只运行一个代理。早于 v2.1 的代理永远不会收到命令，即使它取代了较新的代理；命令会等到较新的代理回来。切勿让主机磁盘的副本与原主机同时运行。两者的存储相同，各自都可能交付同一条命令。
:::

**移动设备或重用令牌。** 把设备移到另一个网关，不会撤回旧网关已经接受的命令。如果设备在旧网关处仍可到达，旧代理可能会把命令交给它。平台不会通过新网关发送该命令。

把某个设备的令牌重新用于另一台设备之前，请确认旧设备与代理的会话已经结束，并且旧设备无法再次连接。代理会把命令交给在该令牌的命令主题上监听的任何客户端。

通过网关下发配置（预览）也有同样的限制，而且影响更大：如果删除某个设备，再把它的令牌用于同一网关后面的另一台设备，代理会保留旧设备的交付历史。这时，旧设备迟到的结果可能会记到新设备名下，旧设备遗留的待处理请求也可能取得新设备的配置。请为新设备使用新的令牌。

**结果为 `UNKNOWN` 时。** 设备可能已经执行。再次发送命令之前，请先检查设备。

**控制声明。** 经由代理的命令不受控制声明保护，因为代理会在之后才交付。强制执行声明的租户不能以这种方式发送命令：命令会一直未交付，直到过期。曾通过代理发送过命令的租户不能开启强制执行。

### 控制台中的代理 {#agent-status}

:::note 预览
**边缘代理**页面和 `edgeAgents` 查询在此版本中为[预览](./versioning-policy.md)功能。
:::

**Connect → Edge agents（连接 → 边缘代理）**列出每个网关：代理版本、最近一次报告的时间、其后的设备数量、仍保存的事件、因存储已满而丢失的事件，以及在主机上等待的命令。已停用的网关始终显示为**Disabled（已停用）**。已启用的网关在首次报告前显示为**No report（无报告）**，距上次报告超过三个报告间隔时显示为**No contact（失去联系）**。

代理在每次连接时报告，之后每隔 `status.intervalSeconds` 报告一次，使用其网关设备自己的报告主题。无需开启任何设置。上行断开期间不会保存报告，下一次报告携带当前状态。

:::warning 先升级平台
早于 v2.1 的平台不认识此报告，会把每一条记录为失败消息。请先升级平台再升级代理，或在此之前设置 `status.disabled`。
:::

### 从平台升级代理 {#agent-upgrade}

:::note 预览
边缘代理的远程升级在此版本中为[预览](./versioning-policy.md)功能。
:::

代理把新版本作为其网关设备的一次普通签名[空中升级](../concepts/over-the-air-updates.md)来接收。它只安装由自己持有的密钥签名、且比当前运行版本更新的版本。如果新版本没有按时连接到平台，代理会重新启动之前的版本。

**每个现场准备一次**，使用包含此功能的代理版本：

1. 把[签名者](../concepts/over-the-air-updates.md#signers)的公钥以 PEM 文件形式复制到主机。
2. 在代理配置中设置 `update.enabled`、`update.trustedKeysFile` 和 `update.downloadOrigin`，然后重启代理。存储目录必须位于允许运行程序的文件系统上，并有空间再容纳两份代理程序。

**升级一个代理：**

1. 下载适合该主机的发布归档，核对后解压出 `dc-edge-agent`。升级内容是这个文件，不是归档。
2. 把它添加为固件制品。组件为 `edge-agent/linux-arm64` 或 `edge-agent/linux-amd64`，版本为发布版本去掉开头的 `v`（例如 `2.1.1`），兼容配置文件为网关设备所用的配置文件。上传文件并[签名](../guides/signing-updates.md)。
3. 从**连接 → 边缘代理**打开网关，在其**命令**选项卡的**更新**部分分配该制品。现场较多时，对一组网关使用[发布](../concepts/over-the-air-updates.md#rollouts)。

代理重启期间，现场的设备会断开几秒钟。之前发布的内容保留在存储中。

| 情况 | 你会看到 |
| --- | --- |
| 新版本连接到平台 | 升级以 `UPDATED` 结束，代理列表显示新版本。 |
| 新版本停止，或在 `update.confirmSeconds` 内没有连接 | 之前的版本重新启动，升级以 `FAILED` 和 `ROLLED_BACK` 结束。如果新版本连接之前主机或代理重启，结果相同。 |
| 文件损坏，或由代理没有的密钥签名 | 不会运行。升级以 `FAILED` 结束，代码为 `VERIFICATION_FAILED`、`SIGNATURE_INVALID` 或 `UNKNOWN_SIGNER`。 |
| 版本相同或更旧 | 升级以 `FAILED` 和 `DOWNGRADE_REFUSED` 结束。 |
| 下载期间链路中断 | 下载从中断处继续。 |
| `update.enabled` 关闭 | 分配保持等待。取消它，或开启该设置。已确认的版本继续运行。 |

你自己安装的程序保持不变，由它启动正在使用的版本。要手动回退，或不经过平台换到其他版本，请安装那个程序并重启代理：它会取代平台发送的任何版本。在容器中，这就是一个新镜像。

### 读取 Modbus 和 OPC UA 设备（预览） {#read-equipment}

代理可以读取现场网络中 Modbus TCP 设备的寄存器和 OPC UA 服务器的值，并将其存储为代理后方设备的测量值。它只读取，从不向设备写入。该功能默认关闭，并且需要两项彼此一致的设置：代理自身配置文件中的清单，以及平台下发的计划。

**1. 现场列出允许读取的内容**，写在代理的配置文件中。更改后需要重启代理。

:::warning 请先替换已安装的程序
添加此配置块之前，请先将已安装的代理程序或容器镜像替换为此版本。仅[从平台升级](#agent-upgrade)是不够的：已安装的程序会先读取配置文件，再启动升级后的版本，而旧版程序会拒绝此配置块。这样整个代理都会停止运行，本地设备的事件也不再处理。出于同样的原因，恢复到旧版程序或镜像之前，请先删除此配置块。
:::

```json
"industrialReads": {
  "enabled": true,
  "endpoints": [
    {
      "name": "press7",
      "driver": "modbus-tcp",
      "address": "10.20.0.17:502",
      "children": ["press7-motor"],
      "registers": [{ "unit": 1, "table": "input", "first": 0, "last": 99 }]
    }
  ]
}
```

`address` 是确切的私有 IP 地址和端口，不能是主机名；暂不支持链路本地地址（169.254.x.x）。`children` 是可以接收该设备数值的设备，每个都必须已分配给该网关。`registers` 从零开始计数，首尾都包含在内。

该示例用于 Modbus TCP。[OPC UA](#read-opc-ua) 需要其他设置。

**2. 平台说明要读取什么。**在网关设备上设置属性 `industrialReadsV1`，作用域为 `SHARED`，类型为 `JSON`，并在网关使用的设备配置文件中将该键声明为[设备配置](../guides/connecting-a-device.md#reserved-device-topics)，然后发布该设备配置文件。

```json
{
  "enabled": true,
  "sources": [
    {
      "endpoint": "press7",
      "driver": "modbus-tcp",
      "intervalSeconds": 5,
      "points": [
        { "child": "press7-motor", "metric": "temperatureC", "unit": 1, "table": "input",
          "address": 12, "type": "int16", "scale": 0.1 }
      ]
    }
  ]
}
```

- `address` 是从零开始的寄存器偏移量，而不是许多手册中的 3xxxx 或 4xxxx 编号：30013 对应 `input` 12。
- `type` 为 `int16`、`uint16`、`int32`、`uint32` 或 `float32`。`byteOrder` 默认为 `big`。仅当类型为 `int32`、`uint32` 或 `float32` 时才能设置 `wordOrder`，其默认值也是 `big`。两项均可设为 `little`。存储的值等于寄存器值乘以 `scale` 再加上 `offset`。
- 一个计划最多包含 8 个端点和 256 个点，合计每秒最多需要 20 个请求。对于同一单元和同一张表，代理将连续的寄存器合并读取，每个请求最多读取 100 个寄存器。
- 计划只要请求了现场清单以外的内容，就会被整体拒绝。此时设备的配置状态显示**已拒绝**及原因。

**预期行为。**每个读数都带有该次读取完成的时间，并与其他数据一样经过同一个[缓冲存储](#the-spool)。失败或跳过的读取不会存储任何内容。从平台上次发送已接受的计划时算起，代理最多可继续读取 24 小时。之后读取会停止，直到平台再次发送该计划。如果无法写入存储目录，读取会在大约十分钟内停止。若要在现场立即停止所有读取，请在 `local.storeDir` 中创建名为 `industrial-reads.stop` 的文件。删除该文件后，如果计划仍然有效且缓冲存储有足够空间，代理即可恢复读取。

代理每秒检查一次缓冲存储的占用率。占用率达到 80% 时暂停设备读取，低于 70% 时恢复。如果使用[优先级类别](#priority-classes)且 `shedToFraction` 低于 0.8，则在达到该比例时暂停，低于该比例的八分之七时恢复。如果缓冲存储在两次检查之间填满，设备读数仍可能挤掉较早的本地事件。此时设备的配置状态显示**已拒绝**，原因为“the local spool is nearly full”；恢复读取后重新显示**已应用**。

Modbus 没有身份验证，也没有加密。请将设备放在只有代理和工厂自身系统能够访问的网络中。不支持串行 Modbus。

#### OPC UA 服务器 {#read-opc-ua}

OPC UA 服务器是同一个 `endpoints` 列表中的一项，用 `opcua` 代替 `registers`：

```json
{
  "name": "line2",
  "driver": "opc-ua",
  "address": "10.20.0.30:4840",
  "children": ["line2-motor"],
  "opcua": {
    "securityPolicy": "Basic256Sha256",
    "serverCertificateFile": "/etc/dc-edge-agent/line2/server.pem",
    "clientCertificateFile": "/etc/dc-edge-agent/line2/agent.pem",
    "clientKeyFile": "/etc/dc-edge-agent/line2/agent.key",
    "username": "reader",
    "passwordFile": "/etc/dc-edge-agent/line2/password",
    "nodes": [{ "namespace": "urn:example:line2", "id": "s=Motor.Temperature" }]
  }
}
```

- **连接始终经过签名和加密。**`securityPolicy` 为 `Basic256Sha256` 或 `Aes256_Sha256_RsaPss`。
- **代理对每台服务器只信任一个证书：**`serverCertificateFile` 中的证书，格式为 PEM 或 DER。它不接受同一颁发者的其他证书，也不会自动信任服务器发来的证书。请从服务器导出该证书并核对其指纹。
- **代理需要自己的证书和 RSA 密钥**，密钥至少 2048 位，两者均为 PEM 格式。证书的使用者可选名称中必须包含应用程序 URI。请在服务器的设置中允许该证书。
- 如果其中任一证书已过期，代理不会连接。替换文件后，下一次连接会使用新文件。
- `username` 和 `passwordFile` 可选，但必须同时设置。不设置时，代理以匿名方式登录。请只授予该用户读取权限。
- 密钥文件和密码文件必须只有其所有者可以读取（`chmod 600`），且所有者必须是运行代理的用户。它们从不发送到平台。
- 代理只从 `nodes` 中列出的节点读取测量值。每次会话开始时和每批读取时，代理还会读取服务器的 `NamespaceArray`。请用 URI 而不是编号填写命名空间：服务器重启后编号可能改变，代理会在每次会话中重新查找。`id` 为 `i=`、`s=`、`g=` 或 `b=` 加标识符。
- 如果服务器地址带有路径，例如 `/server`，请在 `opcua` 中将其设置为 `path`。

计划中的数据源使用相同的节点名称：

```json
{
  "endpoint": "line2",
  "driver": "opc-ua",
  "intervalSeconds": 5,
  "points": [
    { "child": "line2-motor", "metric": "temperatureC", "namespace": "urn:example:line2", "node": "s=Motor.Temperature" }
  ]
}
```

代理按每个间隔请求这些值。只有当值是单个有限数字、状态为 Good 且没有其他附注时，才会存储。其他情况（例如质量为 Bad 或 Uncertain、文本、布尔值、数组，以及过大而无法精确存储的 64 位整数）不存储任何内容，并计为一次故障。存储的时间是代理读取该值的时间；该值是否为当前值，由服务器的质量标记说明。`scale` 和 `offset` 的作用与 Modbus 相同。目前尚不支持订阅。代理不会浏览服务器，也不会连接服务器给出的其他地址。

### 缓冲存储 {#the-spool}

**缓冲采用丢弃最旧内容的环形存储。** 本地存储是持久磁盘缓冲，默认 `1 GiB`。满时丢弃**最旧**的尚未转发事件，以接收新事件，不丢弃最新事件。

**如果磁盘已满**，代理在写入失败时会断开本地 MQTT 客户端的连接，`/healthz` 返回 503。对于断开前丢失的事件，设备可能已经收到 QoS 1 确认。可通过 `devicechain_edge_capture_failed_total` 查看这类写入失败的次数。请清理存储目录以外的文件以腾出空间。代理会自动重新打开存储并继续转发已保存的事件。设备需要重新连接。

每次丢弃都会统计，以缓冲自身首序列减去该代理已转发且已确认事件数计算。后者是投递账目，并且**持久化**，因此重启后计数不会归零。

有一种情况不覆盖：持久计数不存在，例如首次启动或进度文件被删除时，从缓冲当前首序列初始化。之前驱逐的内容视为已处理，因此这种状态下重启会重置证据。如果丢弃计数重要，应在重启间完整保留存储目录。

**缓冲限制字节数，不限制年龄。** 等待事件保留设备上报时间；没有时间的 JSON 事件按代理存储时刻补齐。因此到达平台时，至少与链路中断一样旧，若设备之前也缓冲则更旧。平台拒绝比到达时刻早超过 366 天的读数，长期保留事件到达时会丢失。代理不会警告，应观察 `spool_oldest_age_seconds`。在超过 335 天（28,944,000 秒）时告警，能留下一个月恢复上行链路。

:::caution 重连去重仅覆盖 JSON 载荷
上行恢复后，代理重新转发全部缓冲。对于 **JSON 对象载荷**，会添加重放稳定身份和事件时间，使已经投递消息在云端唯一性检查中合并，仅显示一次。

**其他载荷形状原样转发，采用至少一次投递**，不稳定连接后的重连可能投递两次。边缘代理后使用非 JSON 解码器时，应让读数处理容忍重复。
:::

### 以平台的接受确认来清除事件 {#retire-on-accept}

默认情况下，云端消息代理确认发布后，代理（agent）就会从其 spool 中删除该事件。这个确认只说明消息代理收下了消息，别无其他：MQTT 3.1.1 没有给消息代理提供拒绝消息的方式。消息代理确认之后，平台仍可能丢弃该事件，最常见的原因是租户超过了摄取上限；而按确认就清除事件的代理，此时已经删掉了唯一的副本。

把 `uplink.retireOn` 设为 `accept`，让代理等待平台确认接受带幂等键的事件。**无键事件仍在消息代理确认发布后移除**，并计入 `keyless_retired_total`。带键事件的处理方式如下：

- 事件在平台流上持久存储后，平台会发送一条指明该事件幂等键的**接受确认（acceptance）**。随后代理将其从 spool 中移除。
- 如果平台因租户摄取上限而丢弃事件，会通知代理。代理在 `refused_total{reason="over_ceiling"}` 中计数，保留该事件，并在短暂延迟后再次提供。由于事件本身没有问题，不会写入死信文件。
- 如果平台永久拒绝事件，代理会从 spool 中移除该事件。如果还保留载荷，就写入死信文件，否则增加 `refused_unmatched_total`。
- 如果没有答复，代理会等待 `uplink.acceptTimeoutSeconds` 和两倍 `uplink.connectTimeoutSeconds` 中较长的时间，再用原幂等键重发。平台会将重发的 JSON 事件合并到已有副本中。

答复丢失可能导致重发。**spool 满时可能丢弃仍在等待接受确认的事件。**该模式的代价是排空更慢：事件在 spool 中要多停留一个往返时间加上平台的摄取时间，在卫星链路上，这一差别可以在 `awaiting_accept` 中看到。

:::caution 只在会发送接受确认的平台上启用
平台不发送接受确认时，**带键事件会反复重发，可能填满 spool。**无键事件仍在消息代理确认发布后移除。代理连接时会订阅自己的接受确认；如果平台拒绝该订阅，连接会失败，并给出指明此设置的错误。请先升级平台，再升级代理。会发送接受确认的平台与按确认清除事件的代理仍可一起工作，因此不存在必须同时切换的时间点。
:::

等待接受确认的事件与其他事件一样，计入 `local.spoolMaxBytes`。

#### 按优先级类别丢弃 {#priority-classes}

超出预算的 spool 必须丢掉一些东西。它自身的环形缓冲区无论事件是什么都会丢弃最旧的，因此一次长时间中断可能丢掉早期的告警，却保留后来的杂音。设置 `local.priority.rules` 后，代理会先有意地丢弃。每条规则把令牌匹配某个 glob 的本地设备归入一个类别，第一个匹配的规则生效：

| 类别 | 含义 |
|---|---|
| `safety` | 代理绝不丢弃。 |
| `standard` | 不匹配任何规则的所有事件。在 `bulk` 之后丢弃。 |
| `bulk` | 丢失代价很低的原始高频数据。最先丢弃。 |

当 spool 超过其预算的 `local.priority.shedAtFraction`（默认 `0.9`）时，代理会删除已缓冲的事件，先删 `bulk`，同一类别内先删最旧的，直到回落到 `local.priority.shedToFraction`（`0.8`）以下。以这种方式丢弃的每个事件都计入 `shed_total{class}`，因此丢弃从来不是无声的。

“绝不”有一个边界，那就是预算。如果仅 `safety` 事件就填满了 spool，或者到达速度超过代理释放空间的速度，底层的环形缓冲区仍会驱逐任何类别中最旧的事件，这种损失只会体现在 `dropped_total` 中。`shedAtFraction` 之上的余量使这种情况不太可能发生，但并非不可能。请按最长一次中断期间的 `safety` 流量来确定 spool 的大小。

### 部署代理之前 {#before-you-deploy-an-agent}

- **不配置凭据时，本地 MQTT 监听开放。** 设置 `local.username` 和 `local.passwordEnv` 以要求凭据。开放是受信任局域网中的有效选择，代理启动时会明确警告，使选择可见。无论哪种，都只是网络访问控制，不是逐设备身份；明文 MQTT 会在局域网中明文传送密码。
- **指标和健康端点仅绑定回环地址。** 设计上设备 MQTT 端口是代理唯一向局域网暴露的入口。其他主机抓取代理指标时，需要在该机器上提供转发。

### 边缘代理设置 {#edge-agent-settings}

| 设置 | 默认值 | 作用 |
|---|---|---|
| `instanceId` | — | 必填。转发目标云实例。其他实例的发布不转发，计入 `instance_mismatched_total`。 |
| `local.listenPort` | `1883` | 现场设备连接的 MQTT 端口。 |
| `local.storeDir` | — | 必填。持久缓冲目录，每目录一个代理。 |
| `local.spoolMaxBytes` | `1 GiB` | 缓冲预算，超出丢弃最旧事件，最低 16 MiB。 |
| `local.metricsPort` | `9090` | 仅回环的指标和健康端口，明确设置 `0` 禁用。 |
| `uplink.brokerUrl` | — | 必填。云端 MQTT 转发端点。 |
| `uplink.tenant` | — | 必填。网关设备所属的租户。它是每个上行主题的一部分，也是代理从其设备接收事件的唯一租户。 |
| `uplink.gatewayToken` | — | 必填。该代理所登录的网关设备令牌。**每台网关设备只能有一个代理**：两个代理共用一台会循环互相抢占会话。 |
| `uplink.username` | — | 必填。`{tenant}:{credentialId}`，即网关设备的凭据。缺少租户前缀的名称会在代理启动时被拒绝。 |
| `uplink.passwordEnv` | — | 必填。保存凭据密钥的环境变量。 |
| `uplink.connectTimeoutSeconds` | `30` | 单次上行连接尝试时间上限。 |
| `uplink.backoffMinSeconds` / `uplink.backoffMaxSeconds` | `1` / `60` | 链路中断期间重连退避边界。 |
| `uplink.retireOn` | `puback` | 什么会把事件从 spool 中移除：`puback`（消息代理确认了发布）或 `accept`（带键事件等平台确认接受，无键事件等消息代理确认发布）。参见[以平台的接受确认来清除事件](#retire-on-accept)。 |
| `uplink.acceptTimeoutSeconds` | `120` | 使用 `retireOn: accept` 时，重试前等待此值与两倍 `uplink.connectTimeoutSeconds` 中较长的时间。请设为大于链路往返时间加平台摄取时间。 |
| `commands.enabled` | `false` | 接收发往此代理后设备的命令。参见[发往代理后设备的命令](#agent-commands)。 |
| `commands.maxAgeSeconds` | `3600` | 命令在主机上等待其设备的最长时间。更早过期的命令以其自身的过期时间为准。最大 604800（7 天）。 |
| `commands.inboxMaxBytes` / `commands.responsesMaxBytes` | 各 `64 MiB` | 等待中的命令和应答的磁盘预算。收件箱满时拒绝新命令，绝不丢弃已持有的命令。应答空间满时会删除最早的应答。下限为 1 MiB。 |
| `commands.retryDelaySeconds` | `5` | 本地交付失败后再次尝试前的等待时间。请让它远小于 30 秒：代理只在从平台收到命令后的 30 秒内交付该命令。等待时间更长时，重试来得太晚，命令要等平台再次发送，或者未交付就过期。 |
| `status.disabled` | `false` | 关闭代理[关于自身的报告](#agent-status)。 |
| `status.intervalSeconds` | `60` | 代理的报告间隔，10 到 3600。 |
| `update.enabled` | `false` | 允许平台[升级此代理](#agent-upgrade)。 |
| `update.trustedKeysFile` | 无 | 代理接受其签名的公钥的 PEM 文件。开启 `update.enabled` 时必填。 |
| `update.downloadOrigin` | 无 | 平台的 `https` 源，代理只从这里下载。开启 `update.enabled` 时必填。 |
| `update.confirmSeconds` | `600` | 新版本必须在多长时间内连接，否则重新启动之前的版本，60 到 86400。打开主机上已存储事件所需的时间也计算在内：磁盘较慢的主机请保留默认值或设得更大。 |
| `local.priority.rules` | 无 | 按设备令牌 glob 划分的优先级类别：`safety`、`standard`、`bulk`。参见[按优先级类别丢弃](#priority-classes)。 |
| `local.priority.shedAtFraction` / `local.priority.shedToFraction` | `0.9` / `0.8` | 开始丢弃时的 spool 填充比例，以及停止丢弃时的填充比例。 |
| `industrialReads.enabled` | `false` | 允许代理[读取 Modbus 和 OPC UA 设备](#read-equipment)（预览）。 |
| `industrialReads.endpoints` | 无 | 允许使用的设备地址、寄存器或节点，以及设备，最多 8 项。 |

## 应监控什么 {#what-to-watch}

Grafana 仪表盘涵盖下列部分指标。Chart 随每个实例附带一个 [Sparkplug 接入](./grafana-boards.md#sparkplug-ingest-board)仪表盘和一个 [LwM2M 接入](./grafana-boards.md#lwm2m-ingest-board)仪表盘。边缘代理的指标永远不会到达实例的 Prometheus，所以它的仪表盘是一个[仪表盘文件](./grafana-boards.md#edge-agent-dashboard)，需要导入你自己的 Grafana。

:::note 这两个服务附带十三条告警
Chart 为 sparkplug-ingest 和 lwm2m-ingest 附带十三条告警规则，见[随附告警](#edge-alerts)：每种传输是否在被读取、卡住的 LwM2M 主实例，两个服务丢弃数据的几种情形，以及 Sparkplug 命令下行通道。**请检查[仪表盘](./grafana-boards.md)上的指标有哪些告警规则**，为缺少规则的指标自行配置告警。边缘代理没有任何随附告警。
:::

所有指标带 `devicechain_` 和服务段前缀：`devicechain_sparkplugingest_`、`devicechain_lwm2mingest_`、`devicechain_edge_`。没有逐设备标签。只有 `command_breaker_state` 带有 `tenant`、`vpartition` 和 `source` 标签，其数量受你配置的来源限制（`vpartition` 由租户决定，最多 64 个取值，不会增加序列），因此抓取不存在高基数风险。

### 随附告警 {#edge-alerts}

| 告警 | 严重程度 | 含义 | 处理方法 |
| --- | --- | --- | --- |
| `Lwm2mIngestLeaderCountNotOne` | critical | 持续 2 分钟，报告持有领导租约的 lwm2m-ingest 副本数不是恰好 1。为 0 时，无人读取 CoAP/DTLS 传输，所有 LwM2M 设备都不可达，尽管每个 Pod 看起来都健康。大于 1 时，两个副本同时在提供服务。 | 查看 lwm2m-ingest 日志，了解没有副本取得租约的原因；通常是平台的消息代理不可达。 |
| `Lwm2mIngestLeaderMetricAbsent` | critical | 持续 5 分钟，lwm2m-ingest 的 Deployment 有可用 Pod，但没有任何副本导出 `is_leader` 序列，因此 `Lwm2mIngestLeaderCountNotOne` 无法触发（空的总和不是 1，而是什么都没有）。无法得知 CoAP/DTLS 传输是否在被读取。 | 先在 Prometheus 中检查 lwm2m-ingest 的抓取目标（ServiceMonitor 或 PodMonitor 的变更、网络策略、指标端口或 TLS）以及 Pod 的 `/metrics`，再看日志。对于未部署或没有可用 Pod 的区域不会触发；后者由 `InstanceAreaUnavailable` 负责。 |
| `Lwm2mIngestLeaderNotServing` | critical | 持续 5 分钟，某个 Pod 持有 LwM2M 租约，但其 CoAP/DTLS 读取循环没有运行（`is_leader` 为 1 且 `is_serving` 为 0）。它卡在构建任期的过程中，通常是在从 device-state 读取已断言在线的设备，并且因为它一直持有租约，没有备用实例能够接管。没有任何 LwM2M 设备得到服务。 | 查看该 Pod 日志中 `Acquired LwM2M leadership` 前后的内容，然后重启该 Pod，让备用实例取得租约。 |
| `Lwm2mIngestDroppingNotifications` | warning | 过去 10 分钟内，持续 10 分钟，lwm2m-ingest 因接入失败或被拒绝（包括背压）而丢弃了 Notify 消息的读数。Notify 路径没有重试，因此上报不频繁的设备会丢失其读数。 | 检查消息代理、入站事件流的积压（参见[接入链路背压](./observability.md#ingest-backpressure)）以及 lwm2m-ingest 日志。计入 `notify_ingest_dropped_total`。 |
| `SparkplugIngestLeaderCountNotOne` | critical | 持续 2 分钟，报告持有租约的 sparkplug-ingest 副本数不是恰好 1。为 0 时，没有任何 Sparkplug 来源在被读取。大于 1 时，两个副本连接相同的来源。部署时未配置来源的 Pod 永远不会取得租约，其值永久为 0。 | 为该 Pod 配置来源，或将该服务从部署中去掉。否则查看 sparkplug-ingest 日志，了解没有副本取得租约的原因。 |
| `SparkplugIngestLeaderMetricAbsent` | critical | 持续 5 分钟，sparkplug-ingest 的 Deployment 有可用 Pod，但没有任何副本导出 `is_leader` 序列，因此 `SparkplugIngestLeaderCountNotOne` 无法触发。无法得知是否有 Sparkplug 来源在被读取。 | 先在 Prometheus 中检查 sparkplug-ingest 的抓取目标（ServiceMonitor 或 PodMonitor 的变更、网络策略、指标端口或 TLS）以及 Pod 的 `/metrics`，再看日志。对于未部署或没有可用 Pod 的区域不会触发；后者由 `InstanceAreaUnavailable` 负责。 |
| `SparkplugIngestBrokerUnreachable` | warning | 过去 10 分钟内，持续 10 分钟，sparkplug-ingest 连接某个已配置的 Sparkplug 代理失败。就绪状态刻意不以代理可达为条件，因此 Pod 看起来健康，而该来源什么也没有接入。 | 主机错误、凭据被拒绝或代理故障都会触发。sparkplug-ingest 日志会指出来源和原因。计入 `connect_failures_total`。 |
| `SparkplugIngestSubscriptionRefused` | warning | 过去 15 分钟内，持续 5 分钟，某个 Sparkplug 来源因其代理接受了连接，却拒绝或从未确认某个分组订阅，而被放弃并重试。只要有任一分组被拒绝，该来源就不接入其任何分组，也从不宣告 ONLINE。 | 将代理对该来源凭据的访问规则与为其配置的分组进行比较；最可能是该凭据无权读取其中某个分组。计入 `subscribe_failures_total`。 |
| `SparkplugIngestDroppingData` | warning | 过去 10 分钟内，持续 10 分钟，sparkplug-ingest 放弃了它已接受的消息：其读数或在线状态转换在重试预算用尽后、在背压下立即，或在关闭时被丢弃。Sparkplug 主机不会得到代理的重投递，因此每一条都会丢失。 | 检查 device-management 和消息代理，并在 sparkplug-ingest 日志中查找 `Dropping Sparkplug samples`。计入 `ingest_failures_total`。 |
| `SparkplugIngestBackpressureDropping` | warning | 至少 15 分钟内，sparkplug-ingest 因平台在背压下拒绝新事件而立即丢弃已接受的消息（`ingest_drops_total{reason="backpressure"}`）。消息代理和 device-management 均正常，Host 保持在线，而 clean session 的 Host 不会获得重新投递，因此每条消息都会丢失。 | 找出 inbound-events 流中落后的读取方并清理其积压（参见[摄取路径上的背压](./observability.md#ingest-backpressure)）。由于背压丢弃也计入 `ingest_failures_total`，`SparkplugIngestDroppingData` 此时也会触发；本告警说明原因所在。 |
| `SparkplugCommandsUnconfirmed` | warning | 持续 15 分钟，过去 30 分钟内未确认的 Sparkplug 命令数超过同期发布量的 90%，且发布量至少为 20 条。超时的命令可能在窗口开始前就已发布。Sparkplug 没有命令确认机制，命令通路不通时就是这种表现。这些命令记录为 TIMEOUT，而不是失败。 | 检查来源的凭据是否可以在 `NCMD` 和 `DCMD` 主题上发布，`commands.hostRole` 是否与节点的配置相符（节点可能忽略不是其主主机的主机），以及 `commands.confirmWindowSeconds` 是否短于节点的上报延迟。计入 `commands_total{result="unconfirmed"}`。 |
| `SparkplugCommandBreakerOpen` | warning | 连续两分钟，每次回看过去 20 分钟都能看到该来源的断路器处于打开状态（值为 1）的样本。客户代理在命令发布后不到五秒内断开 Host 会话时它会打开，这几乎总是意味着凭据无权在 `spBv1.0/<group>/NCMD/+` 和 `spBv1.0/<group>/DCMD/+/+` 上发布。打开期间，发往该来源的命令立即以未送达失败；该来源的遥测不受影响。 | 在代理上授予发布权限。最后一次采到打开状态 20 分钟后告警才解除。暂停（5 分钟，每次重新打开翻倍，最长 1 小时）结束后断路器进入半开，`command_breaker_state` 读数为 2，只有下一条命令发布后没有断连才会关闭，因此没有待发命令的来源会停在 2，但不会延长告警时间。告警会指出租户和来源。 |
| `SparkplugCommandResponsesFailing` | warning | 持续 5 分钟，sparkplug-ingest 一直在统计无法完成处理的命令，按 `result` 区分：`claim_failed`、`park_failed` 和 `response_failed` 表示无法连接 command-delivery 或其拒绝了调用；`kv_failed` 表示无法写入待确认命令的存储，因此该命令未发布；`publish_failed` 表示一次发布可能到达也可能没有到达节点。 | 检查 command-delivery 和消息代理，以及 sparkplug-ingest 日志。被拒绝的命令和未确认的命令是结果而不是故障，不计入此处。计入 `commands_total`。 |

### 主实例告警 {#no-leader-alert}

两条 `LeaderCountNotOne` 告警是整个部分最关键的信号：零表示无人提供该传输服务，其所有设备都静默不可达。它们在总和不为一时触发，并且刻意**不带 `absent()` 分支**：单独的 `absent()` 会让每个没有运行该服务的实例都告警。对不存在的序列求和得到的是空结果而不是零，所以如果序列消失，仅靠这两条会保持沉默。

这种情况由专门的一对告警负责：`Lwm2mIngestLeaderMetricAbsent` 和 `SparkplugIngestLeaderMetricAbsent`。当 kube-state-metrics 报告该服务的 Deployment 有可用 Pod，而没有任何副本导出 `is_leader` 时触发，也就是 Pod 在运行但抓取已损坏或指标已消失。由于以 Deployment 为条件，服务未部署、被有意缩容到零或没有可用 Pod（最后一种情况由 `InstanceAreaUnavailable` 负责）时它们保持沉默。它们与那条告警一样需要 kube-state-metrics。正常的接管或滚动发布不会触发它们，因为待命副本全程导出值为 0 的 `is_leader`。

未配置来源的 Sparkplug Pod 在初始化时就注册其 `is_leader` 指标，先于检查是否有服务内容，随后永远不会取得租约。它整个生命周期都发布读数为 **0** 的序列，`SparkplugIngestLeaderCountNotOne` 会自行对此触发。这是刻意的：没有内容可服务的传输服务，要么是需要修正的配置，要么是应从部署中去掉的服务。

两服务的 `is_leader` 在副本**取得租约**时变为一，不等领导任期状态构建完成。正常接管不会在重建期间显示无主；但此时可能隐藏**卡在构建**中的主实例。LwM2M 的第二个指标 `is_serving` 可定位，见下文以及上文的 `Lwm2mIngestLeaderNotServing`。

### Sparkplug 接入指标 {#sparkplug-ingestion-metrics}

前缀：`devicechain_sparkplugingest_`。

| 信号 | 含义 |
|---|---|
| `is_leader` | 持有租约的 Pod 为 1，包括正在连接来源时，其他为 0。总和连续两分钟不为 1 时触发 `SparkplugIngestLeaderCountNotOne`。 |
| `connect_failures_total` | 配置的消息代理不可达。增长表示某来源停机，而 Pod 看起来健康。供给 `SparkplugIngestBrokerUnreachable`。 |
| `subscribe_failures_total` | 代理接受连接，却拒绝或未确认某分组订阅，通常凭据无读取权限。来源保持离线，不接入任何分组并重试。增长时触发 `SparkplugIngestSubscriptionRefused`。 |
| `birth_recovery_pending` | BIRTH 未能注册（多数是因为来源的 `deviceTypeToken` 指向尚不存在的设备类型）、正被请求重新 BIRTH 的节点数。持续非零表示有节点或来源没有注册。 |
| `birth_recovery_rebirths_total` | 发给这些节点的 rebirth 命令数，间隔从 10 秒开始翻倍，最长一分钟，第五次请求后改为每小时一次。该序列在 `birth_recovery_pending` 非零时持续增长，表示注册一直失败。 |
| `messages_total` | 入站 Sparkplug 流量。活跃设备群中平线表示订阅丢失或来源死亡。 |
| `presence_emitted_total` | 产出的连接/断开信号。 |
| `rebirth_requests_total` | 请求节点重新宣告的次数。持续增长表示节点无法重新同步。存活探测发出的 rebirth 也计入此处，因此带静默设备的设备群会在每个 `presence.probeSeconds` 内持续出现分散的少量增长。 |
| `presence_probes_total` | 得出结论的存活探测次数，按 `trigger` 区分：`connect`（每个代理会话运行一次的协调）或 `periodic`（稳定会话上轮转的每个时段一次，每个 `presence.probeSeconds` 内访问每个节点一次）。探测要求其负责的已静默 ASSERTED 设备所属节点 rebirth，并将未回答的设备标记离线；未发现静默设备的时段同样计数。**已连接主机上 periodic 序列必须上升。** 平线表示探测未运行，而安静的设备群与从未运行的探测在其他方面无法区分。 |
| `presence_probe_disconnects_total` | 存活探测因窗口内未回答 rebirth 而标记离线的 ASSERTED 设备数，按同一 `trigger` 区分。健康设备群中接近零。持续的 `periodic` 速率表示节点与主机之间正在丢失死亡证书。 |
| `rebirth_enqueued_total` / `rebirth_dropped_total` | 会话状态机请求的 rebirth，以及发布队列已满而未接收的数量。丢弃属于延迟信号，不等于终止失败：节点下一窗口会重新请求。但持续丢弃表示请求速度超过发布速度。结合只统计实际发上线路、受发布能力而非需求限制的 `rebirth_requests_total`：**丢弃且请求量升至稳定上限**表示扇出超过健康发布者能力；**丢弃且请求量平线**表示发布本身卡住，应检查代理连接。 |
| `unknown_device_dropped_total` | 关闭自动注册时，无对应设备身份的流量。 |
| `decode_errors_total` | 格式错误载荷。 |
| `ingest_failures_total` | 已接受消息的读数，或 birth/death 声明的连接和断开转换被丢弃，以及在线状态协调产生但无法存储的断开批次。读数在平台背压时立即丢弃；其他情况在重试耗尽后（设备管理或代理不可达，或平台代理未确认发布），等待重试的发布队列已满时，或连接关闭期间丢弃。拆分为多事件的消息，其中部分事件可能已存储。clean-session 主机没有重投递，因此这些内容均丢失。供给 `SparkplugIngestDroppingData`。 |
| `ingest_drops_total` | 按摄取被放弃的原因拆分的 `ingest_failures_total`，原因在 `reason` 中：`backpressure`（平台因某个读取方落后而拒绝；不重试）、`retry_exhausted`（重试预算用尽后 device-management 或平台消息代理仍不可达）、`queue_full`（等待重试的发布队列已满）、`shutdown`（连接或领导任期正在结束）、`no_publisher` 和 `unplaced`（租户没有有效的分片组放置；不重试，也不是背压，因此不会触发 `SparkplugIngestBackpressureDropping`）。每次丢弃恰好计入一个原因，并计入保持不变的 `ingest_failures_total`。每个原因自启动起即以 0 导出。供 `SparkplugIngestBackpressureDropping` 使用。 |
| `ingest_samples_shed_total` | 租户超过接入限额而丢弃的 DATA 读数，表示发送量超过层级允许值。 |
| `tenant_deleted_dropped_total` | 租户正在删除而拒绝的流量。 |
| `samples_too_old_dropped_total` | 时间戳早于主机接收时刻超过 366 天的读数，消息其他部分仍存储。超过这么久未变化的指标，每次 birth 都会丢弃；未设时钟、时间接近 1970 的节点全部读数会丢弃。服务警告日志列出设备。 |
| `commands_total` | 下行通道处理的命令，按 `result` 区分。结果：`published`、`confirmed`、`confirmed_unchanged`、`unconfirmed`、`superseded`、`rearmed`、`parked`、`drained`；拒绝：`refused_disabled`、`refused_breaker`、`refused_expired`、`refused_payload`、`refused_not_allowed`、`refused_metric`、`refused_datatype`、`refused_reboot_gate`；不属于本服务：`not_served`、`poison`、`claim_lost`、`tenant_gone`；故障：`claim_failed`、`park_failed`、`publish_failed`、`kv_failed`、`response_failed`。在有来源启用命令之前为零。供给 `SparkplugCommandsUnconfirmed`（未确认除以已发布）和 `SparkplugCommandResponsesFailing`（五种故障）。 |
| `commands_awaiting` | 已发布、正等待节点上报所请求值的命令。 |
| `command_confirm_seconds` | 已确认命令从发布到节点上报所用的时间。未确认的命令不在此处观测。 |
| `command_breaker_state` | 按 `tenant`、`vpartition`（租户的放置通道，0-63）和 `source`：0 关闭，1 打开（命令立即失败），2 半开（放行一条命令）。供给 `SparkplugCommandBreakerOpen`。 |
| `command_breaker_trips_total` | 断路器打开的次数。只要采样时观察到打开状态，一次跳闸就可能触发 `SparkplugCommandBreakerOpen`。 |

### LwM2M 接入指标 {#lwm2m-ingestion-metrics}

前缀：`devicechain_lwm2mingest_`。

| 信号 | 含义 |
|---|---|
| `is_leader` | 持有租约的 Pod 从取得租约起为 1。总和不为 1 时触发 `Lwm2mIngestLeaderCountNotOne`。 |
| `is_serving` | Pod 的 CoAP/DTLS 读取循环实际运行后为 1。必须**结合** `is_leader`：这是区分正常重建注册表和卡在重建的唯一方式，其他就绪、存活和 `is_leader` 信号都可能健康。`is_leader == 1 and is_serving == 0` 持续超过正常接管时长时，`Lwm2mIngestLeaderNotServing` 即对此告警。 |
| `active_registrations` / `active_sessions` / `active_observations` | 服务看到的活动设备群。**重启前后观察 `active_observations`**，可发现上述观察关系丢失及恢复。 |
| `registrations_total` / `registration_updates_total` | 设备加入和保持会话。 |
| `registration_expiries_total` | 未注销而注册过期，表示设备消失。 |
| `handshake_failures_total` / `auth_errors_total` | DTLS 失败设备和未预配身份。 |
| `observe_establish_refused_total` | 设备拒绝或其他原因失败的 Observe。**仅支持 1.0 的客户端症状**：用 `4.06` 拒绝 SenML Observe，之后不通知。 |
| `notify_unknown_content_format_total` | 确实发送通知，但格式无法解码。仅支持 1.0 的客户端该值为零。 |
| `notify_decode_failures_total` | 格式错误载荷。 |
| `notify_records_non_numeric_total` / `notify_records_non_finite_total` / `notify_records_unnamed_total` | Notify 中未产生测量值的读数。**非数值是正常情况**：布尔或字符串 IPSO 读数说明设备正常，该计数可与完全静默区别，否则表面相同。后两项是固件错误：无穷或 NaN，或没有资源路径。 |
| `observation_overflow_total` | 超过每次注册 32 条观察上限，部分资源未观察。 |
| `telemetry_too_old_dropped_total` | 读数时间早于适配器接收时刻超过 366 天，Notify 其他部分存储。服务警告日志列出设备。 |
| `ingest_messages_shed_total` / `ingest_samples_shed_total` | 超出租户接入上限的 Notify 消息和读数。 |
| `notify_ingest_dropped_total` | 平台拒绝或无法接收，导致读数丢弃的 Notify，包括背压期间。没有重试，下一 Notify 取代丢失内容。拆分消息的前部分事件可能已存储。供给 `Lwm2mIngestDroppingNotifications`。 |
| `shadows_reconstructed_total` | 领导权变更后重建的在线状态，突增是故障切换特征。 |
| `commands_failed_total` / `commands_not_served_total` | 未成功到达的下行指令。 |
| `command_live_claim_errors_total` | 因指令投递服务无法确认而**未执行**的指令。每个指令在到达设备前立即向指令投递服务确认，未确认绝不发送。持续增长表示 LwM2M 指令都无法到达设备，**应为此告警**。指令会重试，不会丢失。 |
| `commands_stale_dispatch_total` | 平台已重新准备或发送指令，因此丢弃的投递。**不是故障**，每次都代表避免了一次重复物理执行。中断或切换后增长是正常现象。 |
| `commands_overflow_parked_total{reason}` | 在指令投递服务暂存以便稍后发送的指令。`full`：设备队列已满，响应慢。`offline`：没有活动连接。`bind`：刚连接，等待指令尚未交付；**故障切换后预期突增**，设备同时重连。`unconfirmed`：前面的指令无法确认。 |
| `command_overflow_blocked_total` | 无法足够快暂存指令而必须等待的次数。只在指令投递服务缓慢或不可达时增长，此时所有 LwM2M 指令都等待。 |
| `command_drain_turns_total` | 排空轮次，每轮最多投递某设备 4 个暂存指令。本指标增长而 `commands_overflow_parked_total` 平线，表示正在清除积压。 |

### 边缘代理指标 {#edge-agent-metrics}

前缀：`devicechain_edge_`。

| 信号 | 含义 |
|---|---|
| `uplink_connected` | 0 表示现场正在缓冲。 |
| `spool_oldest_age_seconds` | **首要积压信号**，按实际时间表示代理落后多久。 |
| `spool_used_bytes` / `spool_limit_bytes` | 缓冲距离开始丢弃还有多少余量。 |
| `dropped_total` | **数据已经丢失**，为腾出空间驱逐最旧事件。任何增长都是真实丢失。 |
| `forward_errors_total` | 转发失败次数，事件仍缓冲以便再次投递。 |
| `received_total` / `forwarded_total` | 接收和转发吞吐。 |
| `malformed_total` | 无法转发而被丢弃的事件，避免阻塞后续队列。 |
| `tenant_mismatched_total` | 指向 `uplink.tenant` 之外租户的设备发布。它们不会缓冲或转发。 |
| `body_credentials_stripped_total` | 转发前从事件正文中移除的凭据成员数。设备应停止发送它们。 |
| `refused_total{reason}` | **为该网关被拒绝的事件。** `not_gateway_child`：平台因事件所属设备未分配给该网关或不存在而拒绝它。`gateway_self` 和 `invalid_device_token`：代理不愿发送。`over_ceiling`：平台因租户摄取上限丢弃了该事件。`other`：此版本代理不认识的原因。任何增长都需要关注；参见[网关身份](#gateway-identity)。 |
| `commands_refused_total{reason}` | 代理可以为 `device_mismatch`、`device_replaced` 和 `inbox_full` 报告命令未送达。其他拒绝不会发送答复。`another_store`（命令存储不同）和 `device_replaced`（设备已更换）在首次出现相应拒绝时才显示。`inbox_full`：设备本地的命令收件箱已达到 `commands.inboxMaxBytes`，且绝不会为腾出空间而驱逐较旧的命令，因此命令无法送达该站点的设备。这是需要处理的一项：设备没有消费其命令，或者上限过小。`bad_envelope`、`device_mismatch`、`too_large` 和 `gateway_self`：平台发来了代理无法处理的命令（格式错误、指向另一台设备、超过 256 KiB，或发给网关自身）；预期为 0，上升即平台侧故障。`forged` 和 `token_reused`：代理之外的东西写入了代理的命令主题，或将命令令牌重用于另一台设备；通常是本地 MQTT 客户端所致。预期为 0。 |
| `command_responses_refused_total{reason}` | 代理不愿转发给云端的本地设备命令应答。所有原因都以 0 预先存在。`duplicate` 属于常规噪声：设备应答了代理已处理完毕的命令，代理会重放其已记录的应答。`unknown_command` 出现在数据目录被替换或清空之后，或针对本代理从未持有的命令的应答。其余表示设备行为异常或有本地客户端：`not_owner`（应答另一台设备的命令）、`not_dispatched`（应答代理从未交给它的命令）、`nonce_mismatch`（引用了错误的下发）、`undecodable`、`bad_subject` 和 `forged`（并非由本代理写入）。除 `duplicate` 之外的拒绝持续出现时，相应命令会一直没有应答，直到超时。 |
| `command_inbox_depth` | 已持久保存在本机、尚未送达或过期的命令数，在代理的周期性清扫中刷新。两次命令之间应回到 0。`uplink_connected` 为 1 而深度持续偏高，说明本地设备没有取走其命令；深度达到收件箱上限时就会出现 `commands_refused_total{reason="inbox_full"}`。 |
| `accepted_total` / `awaiting_accept` | 使用 `retireOn: accept` 时：平台表示已持有的事件数，以及已发布但仍在等待其答复的事件数。`awaiting_accept` 持续上升而 `accepted_total` 不增长，说明平台没有发送接受确认。 |
| `over_ceiling_total` / `unaccepted_total` | 使用 `retireOn: accept` 时：平台因租户摄取上限丢弃的事件数（每个都被保留并再次提供），以及因未及时收到答复而再次提供的事件数。 |
| `keyless_retired_total` | 使用 `retireOn: accept` 时：载荷不是 JSON 对象的事件数。它们没有幂等键，平台无法对其确认；代理在消息代理确认发布时清除它们，并在此计数。 |
| `shed_total{class}` | 代理为保持在丢弃阈值之下而有意删除的已缓冲事件数。`safety` 保持为 0。 |
| `refused_kept_total` / `refused_unmatched_total` | 写入 `refused-events.jsonl` 的被拒绝事件数 / 其事件已不在本机保留的拒绝数（平台的 `failed-events` 记录中有它）。 |
| `uplink_inflight` | 等待确认的发布数，最多 64。积压排空期间保持在 64 是正常的。 |
| `local_auth_enabled` | 0 表示现场 MQTT 监听不要求凭据。 |
| `industrial_active` | 仅在启用 `industrialReads.enabled` 时存在：正在按[读取计划](#read-equipment)读取时为 1，没有计划或已停止时为 0。 |
| `industrial_spool_paused` | 仅在启用 `industrialReads.enabled` 时存在：缓冲存储过满、因而不读取设备时为 1。 |
| `industrial_readings_total` / `industrial_faults_total` | 仅在启用 `industrialReads.enabled` 时存在：写入缓冲存储的读数 / 失败的读取、连接和缓冲存储写入。失败不会存储任何值。 |

## 验证范围限制 {#what-is-not-validated}

这些服务的验证有两项限制：

- **没有随项目发布的测试工具演练真实 Sparkplug 设备群。** 项目不对第三方边缘节点或消息代理进行端到端驱动，Sparkplug 行为由针对平台自身实现的测试覆盖。
- **LwM2M 路径验证更充分。** 使用独立第三方 LwM2M 客户端栈，并从服务端读取判断结果，防止行为错误的客户端制造通过结果。套件按计划运行，属于参考验证，不是发布门禁。

边缘代理由自身测试覆盖，没有集群内部署验证。推广到设备群前，先在一个现场试点部署。
