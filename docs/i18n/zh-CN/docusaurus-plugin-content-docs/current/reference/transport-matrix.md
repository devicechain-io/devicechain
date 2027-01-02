---
sidebar_position: 2
title: 传输能力矩阵
---

# 传输能力矩阵 {#transport-capability-matrix}

本页说明每种传输方式目前在各个方向上具备的能力，并明确列出缺口。

:::info 以代码为准
本页的文字根据实现手动维护，因此可能落后于实现。设备传输表和 LwM2M 操作表中的符号则不同：它们由一套一致性测试自动生成，
该测试使用第三方编写的客户端（Eclipse Paho、Eclipse Leshan、Eclipse Tahu 和 curl）驱动真实实例，
其中每个实心圆都对应在较新构建上通过的检查，而每项检查都曾先在人为植入的缺陷上被证明会失败。
如果本页与你的实例不一致，以实例为准。以下每项说明均根据实现该能力的服务核实，而非来自设计文档；
无法通过这种方式确认的内容会明确标注，不会擅自补全。
夸大平台能力的单元格属于本页的缺陷，请[报告](../getting-help.md)。
:::

## 如何阅读本页 {#how-to-read-this-page}

每项能力只有三种状态，没有第四种：

| | | |
| --- | --- | --- |
| ● | **完整** | 已实现，没有该方向特有的限制。影响整个传输方式的一般注意事项在备注中说明。 |
| ◐ | **部分** | 已实现，但缺少某些具体能力。备注会说明缺少什么；根据该行设计系统前请先阅读。 |
| ○ | **无** | 尚未实现。如果这是有意决定而非未完成的工作，备注会说明，两者对规划的意义完全不同。对于**写入**，备注还会说明仍然发送命令时的结果，因为各行的行为不同。 |
| — | **不适用** | 该方向对此行没有意义。它不等于“无”，也绝不代表“未知”或“计划中”。 |

区分 ● 与 ◐ 的规则适用于本页每一行：只要平台可能丢失、截断或拒绝某些内容，
却**不告诉任何人**，该方向就是 ◐，即使该传输整体上是这里最完整的一种。
● 仅用于没有这种缺口的方向。这也是 HTTP 接入的订阅能力为 `●`，而平台代理不是的唯一原因：
超过租户接入限额时，HTTP 向发布者返回 `429`；代理路径则在设备已经收到 PUBACK 后丢弃消息，不向发布者传递任何信息。

HTTP 命令拉取和 LoRaWAN 集成下行在规范中以 `basis: "prose"` 声明为 `◐`。
下文描述其支持范围和限制；已记录的测试运行并未测量这两项能力。

各方向均从平台的角度命名：

- **读取**：平台向设备请求一个值，并在该次交互中取得响应。
- **写入**：平台设置设备上的值，或要求设备执行操作。
- **订阅**：设备发送读数，而无需每次都收到请求。

设备传输表中没有 `—`。所有设备传输的三个方向都有意义，因此其中的**无**始终是对一个实际问题的实际回答。

## 设备传输 {#device-transports}

设备如何接入平台，以及平台如何与设备反向通信。

{/* conformance:table device-transports */}

| 传输 | 读取 | 写入 | 订阅 |
| --- | :---: | :---: | :---: |
| [MQTT](../guides/connecting-a-device.md#mqtt)（平台代理） | ○ | ◐ | ◐ |
| [HTTP](../guides/connecting-a-device.md#http) | ○ | ◐ | ● |
| MQTT（外部代理） | ○ | ○ | ◐ |
| [Sparkplug B](../concepts/sparkplug.md) | ○ | ◐ | ◐ |
| [LwM2M](../concepts/lwm2m.md) | ◐ | ◐ | ◐ |
| [入站集成](../guides/inbound-integrations.md)（LoRaWAN 网络服务器、webhook） | ○ | ◐ | ◐ |

MQTT 5 QoS 0 监听器是预览代码，在此版本中不会部署。设备继续使用表中的平台消息代理端点。请将 chart 值 `brokerAdmin.mqtt5Preview` 保持为默认的 `false`；它只设置 broker-admin 作业的拓扑，不会部署监听器。

### MQTT：平台代理 {#mqtt--the-platform-broker}

这是默认路径，也是最完整的路径。代理是 NATS 内置的 MQTT 服务器，无需另外运行代理。集群外的设备在运维人员开启后，通过 TLS 在 8883 端口连接到它；见[从集群外部连接设备](../deployment/connecting-from-outside.md)。

- **订阅 ◐**：设备向自己的事件主题发布消息，代理在任何平台代码看到消息之前就将其持久捕获。
  认证发生在代理上：连接经过认证并绑定到该设备自身的主题，流水线再核对事件中的设备就是主题所指的设备。事件本身不携带凭据，包含凭据的事件会被拒绝。

  唯一的缺口，也是它不是 `●` 的原因，是租户超过**按读数计量的接入上限**时到达的消息，会向代理确认后被丢弃。
  代理捕获消息时已经向设备发送 PUBACK，因此发布者不会获知此事；这种传输无法返回 `429`。
  如果设备群可能瞬时超过限额，应根据限额进行容量规划，不能依赖设备收到减速通知，因为它不会收到。

  平台自身拒绝新事件时，设备同样不会收到通知（参见[接入路径上的背压](../deployment/observability.md#ingest-backpressure)）。
  代理已向设备确认，因此消息不会被拒绝，而是在捕获流中等待，直到流水线重新接受事件。
  如果拒绝持续太久，填满捕获流，最旧的消息会被丢弃。
  流水线尚未读取捕获流时，`JetStreamDurableStalledBehindStream` 会报告此事；
  恢复读取后则由 `JetStreamDurableLostUnread` 报告。

  即使没有任何拒绝，只要 `event-sources` 在持续负载下跟不上设备的发送速率，同样会发生这种情况。在一次对默认安装进行的 HTTP 与 MQTT 混合流量负载测试中，没有代理重启，捕获流写满，约 7% 到 13% 的 MQTT 流量（全部已被确认）丢失。
  `devicechain_<area>_jetstream_consumer_unread_skipped_total` 会统计这些丢失，`JetStreamDurableLostUnread` 会对此告警，`JetStreamCaptureBacklogGrowing` 和 `JetStreamCaptureBacklogWillOverflow` 会在流写满之前发出警告。

  第三个漏洞是捕获流自身的主节点选举。代理将每条 QoS 1 发布无应答地交给捕获流，这与设备收到的 PUBACK 相互独立。
  若该流更换主节点（与负载高低无关），没有主节点的那几秒内到达的发布不会存到任何地方。
  代理的滚动重启会重启每台服务器，包括主节点，因此每次滚动（包括升级时的滚动）都会打开这个窗口。
  在每秒 12,000 个事件的测试中，一次这样的切换丢失了约五秒的事件；在一次升级演练中，四台设备合计每秒发送
  20 条消息，代理重启期间 11,262 条已确认消息中丢失了 11 条。
  `JetStreamCaptureLeaderChanged` 会报告接入活跃期间的主节点切换。
  `MqttCaptureGapSuspected` 会报告根据代理的 MQTT 消息存储与捕获流的序列号得出的正差值估算。
  可以根据切换时间核查设备自身的记录。

  实例设置 `infrastructure.nats.mqttFailClosed`（默认关闭）可为 QoS 1 堵上第二和第三个漏洞。
  开启后，QoS 1 PUBACK 意味着平台已保存该消息：平台从代理自身的消息存储中读取 QoS 1 事件、命令响应和设备报告。
  存储写满时会拒绝发布，主节点切换中的存储则不会确认发布，因此设备收不到 PUBACK，会重新发送。
  QoS 0 发布保持上述行为，超出租户上限的消息仍会在 PUBACK 之后被丢弃。`dcctl bootstrap` 和 `dcctl upgrade` 用 `--mqtt-fail-closed` 开启它。参见
  [服务质量](../guides/connecting-a-device.md#quality-of-service)和
  [MQTT 故障关闭](../deployment/observability.md#mqtt-fail-closed)。该设置在 1.0 中默认关闭，开启后的上限更低。存储写满时会拒绝发布；存储占用达到 80% 时，存储压力会使新的设备连接退避，直到占用降至 60% 以下。这并不消除代理内存不足或 OOM 的独立限制；实测上限，以及关闭时各路径的丢失上界，见[服务质量](../guides/connecting-a-device.md#quality-of-service)。
- **写入 ◐**：命令可以送出，但投递**仅面向当前在线连接，且没有确认**。
  发布只会到达那一刻已连接并订阅的设备。代理不会为未连接或未订阅的设备保留消息，
  平台也不会获知设备是否收到。系统有意不设 `DELIVERED` 状态：独立于响应确认投递需要这种传输并不提供的确认机制。
  设备答复后命令才算完成，参见[响应命令](../guides/connecting-a-device.md#responding-to-a-command)。
- **读取 ○**：不存在由平台发起的请求/响应原语。你可以把读取表达为响应携带数值的命令，
  但那是你在设备配置文件上定义的协议词汇，并非传输自身提供的能力。

- **客户端证书。** 设备可以不用令牌或密码，而是用 TLS 握手中出示的 X.509 客户端证书认证，MQTT 用户名为 `{tenant}:@x509`，通常无需密码。续期时如果要更换密钥，请先在配置文件中允许更换密钥，再把用当前密钥签名的证明作为密码发送。证书必须链到租户添加的[信任锚](../concepts/device-certificates.md)，既可以固定在某台设备的凭据上，也可以由在设备首次连接时为其注册的证书配置接受。限制如实说明：带名称约束的 CA 会被拒绝，你可以设置定期从指定网址获取 CRL，按信任锚配置的可选 OCSP 检查默认关闭且目前还不会结束已打开的会话（上传 CA 的吊销列表或按指纹撤销某张证书（这也会结束它所影响的打开的会话），禁用凭据或信任锚以在不撤销证书的情况下结束会话，并使用短期证书）。在控制台中，可为证书预配置文件启用[证书原地续期](../guides/device-x509.md#renewal)。续期需要使用 MQTT，且信任锚须关闭 OCSP。宽限期允许证书在过期后续期，绝不会延长证书可用于身份验证的时间。C# SDK 和 Unity 包可以出示客户端证书。见[使用证书连接设备](../guides/device-x509.md)。
- **网关。** 一台设备可以代表其他设备。[边缘代理](../deployment/edge-services.md#gateway-identity)以网关设备的身份登录，并在[网关命名空间](./device-protocol.md#gateway-namespace)中发布每台设备的事件。平台只接受分配给该网关的设备的事件，并明确地拒绝其他事件（原因 `NotGatewayChild`、一个计数器和一条发给网关的通知），而不是让消息代理确认后丢弃。[向边缘代理后的设备下发命令](../deployment/edge-services.md#agent-commands)是预览功能，默认关闭：在代理的配置中用 `commands.enabled` 开启。控制声明不覆盖这类命令，因此强制执行声明的租户无法通过这种方式发送命令。

### HTTP {#http}

使用相同 JSON 事件正文的 `POST` 端点，另有可选的命令轮询。

- **订阅 ●**：`POST /{instanceId}/{tenant}/events` 返回：
  - 事件存入平台入站流后返回 `202`，并带 `X-DC-Event-Id` 回执响应头；
  - 确认租户不存在或拒绝凭据时返回 `401`。如果检查没有明确结果，你可能会收到 `202`，之后事件仍可能被拒绝；
  - 不是 JSON 或为平台拒绝的 JSON（后者在 JSON 响应体中附指向问题值的 JSON Pointer）的正文，或语法无效的租户返回 `400`；
  - 路径中的实例 ID 错误时返回 `404`；
  - 租户超过消息数或读数上限时返回 `429`。此检查先于背压，因此超过自身限额的租户会收到 `429`，绝不会收到背压的 `503`；
  - **平台施加背压时返回带 `Retry-After` 响应头的 `503`**：平台拒绝新事件，防止它们挤掉消费者尚未处理的事件（参见[接入路径上的背压](../deployment/observability.md#ingest-backpressure)）；
  - **因无法构建事件的消息而将其丢弃时返回 `500`**（它携带的凭据无法密封，或事件无法编码）。事件未被存储，重试会以同样方式失败，因此这是终态；`total_msg_build_dropped` 按原因对其计数；
  - **事件无法交给流时返回不带 `Retry-After` 的 `503`。**

  收到 `503` 时应重试：这是唯一能够这样告知你数据可能尚未落地的传输。
  带 `Retry-After` 的 `503` 表明事件肯定未存储，等待指定时间后重新发送。
  没有该响应头的 `503` 表明发布失败；如果失败发生在流已经存储事件之后，重试会重复存储，
  除非事件携带 `altId` 和 `occurredTime`（参见[服务质量](../guides/connecting-a-device.md#quality-of-service)）。
  `429` 同样意味着事件未被接受，它携带 `Retry-After` 响应头，应退避后重试。
  `202`、`400`、`401` 和 `404` 是该次请求的终结响应。
- **写入 ◐ / 读取 ○**：通过可选的 [HTTP 命令拉取](../concepts/commands.md#http-command-pull)
  接收命令。将设备类型的 `commandChannel` 设置为 `HTTP_PULL`；设备轮询命令、确认接收，
  并通过 HTTP 发送响应。命令会等待拉取，但仍受过期时间限制。
  此通道不传递配置或托管更新分配，也没有由平台发起的读取原语。

  默认命令通道仍为 `PUBLISH`。在此设置下，命令会被发布，不会等待 HTTP 轮询；
  没有订阅者的纯 HTTP 设备无法收到它们，命令最终超时。
- 接入监听器终止明文 HTTP，本身没有传输认证；事件凭据放在事件正文中，命令拉取则使用
  bearer 访问令牌。需要 TLS 时，由服务前面的组件提供。

### 自注册 {#self-registration}

使用预配置密钥注册设备时，请用 HTTPS。仅在本地测试时使用 `dcctl device register --insecure-plaintext` 允许 HTTP。这样会明文发送密钥，沿途任何人都能看到。

| 入口 | 能否注册设备？ |
| --- | :---: |
| HTTPS，`POST /api/device-management/provisioning/{tenant}/register` | 能 |
| 平台代理上的 MQTT，使用客户端证书和证书配置 | 能，在首次连接时 |
| MQTT，其他任何方式 | 不能 |
| HTTP 事件接入、Sparkplug B、LwM2M | 不能 |

- 设备出示自动注册配置的密钥和机密、自己的序列号以及自己生成的凭据，然后收到它的设备令牌和 MQTT 客户端 ID。见[设备自注册](../guides/device-self-registration.md)和[端点约定](./device-protocol.md#self-registration)。
- **不存在使用机密、通过 MQTT 连接来注册。**代理认证的是已经存在的凭据。例外是持有客户端证书的设备：[证书配置](../guides/device-x509.md#registration)会在它首次连接时为其注册，无需机密，也不经过此端点。
- 它需要实例的 API Ingress，并按客户端地址和按租户限速，超限时返回带 `Retry-After` 的 `429`。
- Sparkplug B 和 LwM2M 通过它们各自的自动注册设置创建设备，这是独立的机制，不使用自动注册配置。

### MQTT：外部、由运维人员管理的代理 {#external-mqtt-broker}

平台也可以作为客户端连接你已运行的代理，从中接入数据。

- **订阅 ◐**：可以工作，但有四项不足，离开实验环境后都很重要：
  - 连接使用明文，没有 TLS；
  - 不提供代理凭据；
  - 实际效果是至多一次；
  - 超过限额或平台施加背压时被拒绝的消息会被丢弃，不向发布者发送任何信息。

  除非确实需要读取现有代理，否则优先使用平台代理。

  为自己的代理选择 QoS 时，至多一次这一点很重要。
  平台以 QoS 1 订阅，因此丢失不是订阅造成的。会话不持久化，解码交接也位于内存中，
  所以平台已从代理取走、但尚未发布的消息，会在进程重启时丢失。
  提高你这一侧的 QoS 不会改变这一点，平台也不会对不属于自己的代理作持久性保证。

  可能丢失的量有上限：排队等待解码或正在解码的消息（最多 105 条），加上等待平台代理确认的事件，
  最多为 `externalMqtt.publishWindow`（默认 128）。让平台完成收尾的停止，例如滚动更新或把来源交给其他 Pod，
  会先等待这些事件存储完成。发布失败会计入 `total_msg_publish_failed` 并记录日志，不会重试。

  代理重启或连接中断后，平台会自行重连并重新订阅。
  如果代理在启动或重连后拒绝订阅，例如 ACL 变更禁止了主题，**整个 event-sources 服务**会因错误而停止，
  而不是保持连接却不接入任何数据。这会影响平台代理和 HTTP 接入，不只是该来源：
  服务会重启并持续失败，直到代理重新允许订阅。

  **每个来源由一个 Pod 读取，并使用它自己的客户端 ID。**
  平台以 `devicechain:<instance>:<source>:<pod>` 连接代理。它可能会替换 `<source>` 中的特殊字符并添加短后缀来区分客户端 ID。因此两个实例、两个来源或两个
  `event-sources` Pod 不会共用会话。代理为每个客户端 ID 保留一个会话，第二个连接到来时会断开旧连接；
  旧版使用统一共享 ID，曾因此丢失消息。无论运行多少个 `event-sources` Pod，
  同一来源同一时间都只有一个读取者，因为这条路径无法区分“同一消息交给两个 Pod”与“两条消息”。
  其他 Pod 不为该来源建立连接，只待命，但仍提供其余服务。
  如果代理的 ACL、允许列表或客户端 ID 规则按 ID 匹配，请允许以 `devicechain:` 开头的 ID。
  此 ID 超过 23 个字符，即 MQTT 要求代理接受的最短上限；严格执行该上限的代理会拒绝它。

  - **交接。**正常停止的 Pod 会释放来源，另一个 Pod 约两秒内连接。
    突然丢失时（节点故障、`SIGKILL`、内存不足终止），来源约 30 秒加重连时间无人读取。
    会话不持久化，所以这两个间隙中代理交付的消息不会被保留。
  - **接管来源却无法连接的 Pod** 会记录原因、释放来源，并每 15 秒重试。
    它不会停止服务。如果代理拒绝订阅，服务会按上述方式停止。
    服务启动时负责读取来源的 Pod 遇到这两种错误仍会使启动失败，与此前相同。
  - **扩容不会分摊负载。**增加 `event-sources` Pod 增加的是待命者，不是外部来源的读取者。
  - **监控。**`devicechain_eventsources_external_mqtt_owner{source}` 在读取来源的 Pod 上为 1，在其他 Pod 上为 0。
    当某来源连续两分钟没有任何 Pod 读取，或连续两分钟被多个 Pod 读取时，`ExternalMqttSourceNotReadByOnePod` 告警会触发。
  - **重叠。**仍连接着但失去来源所有权的 Pod 会丢弃继续收到的消息，并计入
    `devicechain_eventsources_total_msg_not_owner{source}`，而非存储。
    两个 Pod 都可能存储同一消息的窗口只占一秒的一小部分，不是整个 30 秒租约期。
- **写入 ○ / 读取 ○**：此集成仅用于接入。向这种设备发送命令的行为与上述 HTTP 完全相同：发布、`SENT`，然后 `TIMEOUT`。

### Sparkplug B {#sparkplug-b}

适用于已经在自己的代理上使用 Sparkplug 的现有设备群。

- **订阅 ◐**：解码 NBIRTH/NDATA/DBIRTH/DDATA，包括别名表和序列跟踪，
  BIRTH/DEATH 提供权威在线状态，而非根据超时推断。它不是 `●` 的原因是：**只有数值指标会成为测量值**。
  解码时会跳过布尔、字符串、字节数组、DataSet 或 Template 指标，不生成读数。你可以在 `samples_skipped_total` 中查看 `reason="non_numeric"` 的计数。
  如果设备群的重要信号是布尔值，例如运行标志、故障位，你会看到设备权威地在线，却没有上报任何数据。

  平台施加背压期间（参见[接入路径上的背压](../deployment/observability.md#ingest-backpressure)），
  读数会被丢弃并计数，不重试。BIRTH 和 DEATH 仍被接受，因此在线状态保持正确。
- **写入 ◐：需主动启用，以上报确认。**来源设置 `commands.enabled` 后，发给 Sparkplug 设备的命令会在
  Host Application 的会话上作为 `NCMD` 或 `DCMD` 发布，并在节点之后*上报*所请求的值时确认。Sparkplug
  没有命令确认机制，因此节点未上报的命令以 `TIMEOUT` 结束，而不是失败。该功能默认关闭，在来源的设置中启用
  （`dcctl bootstrap` 和 `dcctl upgrade` 通过 `--sparkplug-source` 接收），参见 [Sparkplug 命令](../concepts/sparkplug.md#commands)。关闭时，发给
  Sparkplug 设备的命令会以不可投递的 `FAILED` 结束，有两项限定：
  - **结果通常很快，但与入队不同步。**命令入队会立即尝试派发。如果这是设备唯一排队的命令，
    在线状态门控会立即令其失败。如果已有其他排队命令，该次尝试会让出，结果在下一轮投递扫描时出现，
    默认每 30 秒一次（可在 5 到 300 之间配置）。
  - **必须配置在线状态门控。**门控根据设备传输报告的状态扣留命令或令其失败。它需要跨服务密钥和
    `device-state` 端点。缺少任一项时，门控关闭（启动时会记录），命令会像其他命令一样派发，最终成为 `TIMEOUT`。
- **读取 ○**：原因相同。

除此之外，平台在 Sparkplug 上发布的内容：启用命令后，是你所发命令的 `NCMD` 和 `DCMD`，QoS 0，不保留；
此外始终有一个内部的 `Node Control/Rebirth` `NCMD`，由 Host Application 自身的会话跟踪发出，用于修复序列缺口。

Host Application 会在 `spBv1.0/STATE/{host_id}` 发布自己的 `STATE` 消息，使用 QoS 1 并保留：
连接时、正常停止时，以及异常终止时作为 Last-Will 发布。
这是 Sparkplug Host 的 birth/death 协议约定，边缘节点会读取它。

:::warning 代理 ACL 必须允许平台发布 `STATE`
配置代理 ACL 时，请允许平台客户端在 `spBv1.0/STATE/{host_id}` 发布。
如果拒绝，Host 会话**从第一次连接起就无法正确工作**。
:::

:::caution Sparkplug 设备身份在代理上确立，而非逐设备认证
Sparkplug 设备的身份来自它发布所用的主题，因此逐事件设备认证模式**不能**阻止代理上的一个发布者
在同一租户内冒用另一个设备的身份。跨租户不会发生这种情况：租户由消息到达时的代理连接固定，
绝不由消息内的内容决定。租户内部的隔离由*你的*代理通过每客户端凭据和主题权限实施。
将共享代理指向某租户前，应先规划好这些设置。
:::

### LwM2M {#lwm2m}

适用于通过 CoAP/UDP 和 DTLS 通信的受限设备。

- **读取 ◐**：通过设备命令实现，并返回响应正文。限制是超过 **8 KiB 的正文会被截断**，
  但响应仍被报告为成功。“有大小上限”不足以描述其行为：内容没有被拒绝，结果也没有部分返回标记，
  因此大型资源读取看起来像是完整返回。
- **写入 ◐**：一次只能写**一个标量资源**。不支持写入对象实例、在一次操作中写多个资源或部分更新。
  值的大小上限为 8 KiB。
- **订阅 ◐**：Observe 可用，但**只解码 SenML-JSON 通知**，其中也**只有数值资源会成为测量值**。
  以布尔值为主的对象完全不会产生遥测数据，与 Sparkplug 的限制相同。

  请提前评估：符合规范但**仅支持 LwM2M 1.0** 的客户端无法生成 SenML，因此会正确拒绝 Observe。
  这种设备仍可注册、驱动在线状态、接受命令，但**完全不报告遥测数据**。
  后续对旧 TLV 格式的解码支持将补上这一缺口。

  可观察对象限于内置且不可配置的允许列表，每个注册最多 32 个观察。
  观察**不能在领导者故障转移后保留**：在线状态会被重建，遥测则只有在各设备续注册时才会重新建立。

  平台施加背压期间（参见[接入路径上的背压](../deployment/observability.md#ingest-backpressure)），
  通知被丢弃并计数，由下一次通知取代。注册和断开连接仍被接受，因此在线状态保持正确。
- 发给休眠设备的命令会被持久保留，在设备下次报到时排空，并记录为 `PARKED`。
  这是唯一一种在传输已经尝试投递之后，仍为设备保留命令而不是丢失命令的情况。
  它并非平台唯一的扣留机制：所有传输，包括代理自身报告设备在线状态的 MQTT，
  在传输明确声明设备不在线时，都在发布前把命令扣留为 `HELD`，在线状态恢复后释放。
  参见[向不在线设备发送命令](../concepts/commands.md#commands-to-a-device-that-is-away)。

#### LwM2M 操作详情 {#lwm2m-operations-in-detail}

{/* conformance:table lwm2m-operations */}

| 操作 | | 备注 |
| --- | :---: | --- |
| Read | ◐ | CoAP GET；响应体按设备发送的原样返回，采用设备自己的内容格式（非文本时以 base64 返回，例如 TLV）；超过 8 KiB 的响应被无声截断，仍报告成功 |
| Write | ◐ | 单个标量资源，仅支持替换 |
| Execute | ● | 可以带参数或不带参数。针对 Device 对象出厂重置资源（`/3/0/5`）的原始 Execute 会被以 `COMMAND_DESTRUCTIVE_REFUSED` 拒绝；计划提供带确认的具名操作 |
| Reboot（`lwm2m.reboot`） | ● | 具名命令，执行设备对象的 Reboot 资源；不带参数 |
| 读取设备信息（`lwm2m.readDeviceInfo`） | ◐ | 具名命令，读取设备对象的制造商、型号、序列号、固件版本和电池电量，并列出设备不具备的资源。支持解码 text/plain 和 LwM2M TLV 应答 |
| 设备信息采集 | ◐ | 注册时会读取一次相同的资源，并记录为客户端属性；每台设备每小时最多一次，且绝不会延迟注册或遥测。支持解码 text/plain 和 LwM2M TLV 应答 |
| Observe | ◐ | 仅 SenML-JSON；仅数值资源；固定对象允许列表；每个注册最多 32 个 |
| Discover | ○ | 未实现 |
| Create | ○ | 未实现 |
| Delete | ○ | 未实现 |
| Write-Attributes | ○ | 未实现，无法通过平台设置通知阈值范围 |
| Bootstrap | ○ | 未实现；Bootstrap 服务器在规划中 |

设备信息的两个单元格仍为 `◐`：已记录的符合性测试测量的是旧版仅支持 text/plain 的实现及其
TLV 限制。当前实现也能解码 TLV，但尚未通过新一轮测试测量；记录的结果和限制检查均未修改。
这不表示 Observe 已支持 TLV 解码。

在 DTLS 握手时，每台设备使用预共享密钥进行认证。启用证书认证后，你也可以使用已注册的 X.509 客户端证书（预览）。原始公钥凭据仍在规划中。

### 入站集成 {#inbound-integrations}

ChirpStack 或 The Things Stack 这样的网络服务器，或任何能 `POST` JSON 或字节的系统，会把设备的数据转发到租户的[集成](../guides/inbound-integrations.md)。设备从不连接 DeviceChain。

- **订阅 ◐**：平台把发送方提供的解码值存储为普通测量。它不是 `●` 的原因：租户超出接入额度时到达的消息会返回 `202` 并被丢弃，因为拒绝反正也会丢失它，而且有些网络服务器会暂停被拒绝的 webhook。因此发送方得不到通知。没有适用的配置文件解码器时，没有任何解码内容的上行会被确认，但不存储任何内容，并被计数。`IntegrationShedAccepted` 和 `IntegrationUndecodedHigh` 会报告这两种情况。在设备配置文件上编写的[载荷解码器](../guides/payload-decoders.md)可以改为在平台中解码原始帧；它从 v1.2 起可解码实时上行。
- **写入 ◐ / 读取 ○**：可选的 [LoRaWAN 下行](../guides/inbound-integrations.md#lorawan-downlink)
  可在 ChirpStack v4 或 The Things Stack v3 上将命令加入队列。要为通用集成排队发送命令，请启用
  `functionalAreas.outbound-connectors.config.lpwanDownlink.enabled`，并将集成关联到已发布的
  `lorawan_downlink` 连接器，将其 `networkServer` 设为 `"webhook"`。非确认下行会报告命令已入队。
  确认下行会等待设备确认。Webhook 下行要求设备具有 `lorawan.deveui` 别名；确认下行还要求连接器模板中包含 `{{correlationId}}`，并收到匹配的确认。适配器关闭时，发给最近一次通过集成
  上报的设备的命令会被接受，然后在下一次投递扫描时以 `COMMAND_TRANSPORT_UNSUPPORTED`
  失败，该失败是最终结果。适配器开启时，如果集成没有可用的网络服务器链路，适配器会
  以未发送拒绝该命令。从未上报过的设备没有记录的传输，因此它的命令会被下发并过期，
  直到首次上报。平台记录最近一次上报的传输；同时使用 MQTT 的设备在通过 MQTT 上报后
  可以再次接收命令。

## 出站连接器 {#outbound-connectors}

规则触发时平台向哪里发送数据。连接器是单向接收端，没有设备方向，
所以**读取**和**订阅**标为 `—`，而不是 `None`。

| 连接器 | 读取 | 写入 | 订阅 | 备注 |
| --- | :---: | :---: | :---: | --- |
| `httpCall` webhook | — | ● | — | 仅 `POST`；非 `POST` 方法会被拒绝 |
| `publish` → MQTT | — | ● | — | QoS 0/1/2；用户名和密钥；`tcp`、`mqtt`、`ssl`、`tls`、`mqtts`、`ws`、`wss` URL；**没有 TLS 设置**，见下文 |
| `publish` → Kafka | — | ● | — | TLS；SASL `PLAIN`、`SCRAM-SHA-256`、`SCRAM-SHA-512` |
| `publish` → AWS SNS | — | ● | — | 仅支持每租户静态凭据 |
| `publish` → AWS SQS | — | ● | — | 仅支持每租户静态凭据 |
| `publish` → Google Pub/Sub | — | ○ | — | **不可用**：写入时即被拒绝，见下文 |

Kafka 有真正的 `tls` 开关；MQTT 连接器配置则**没有任何 TLS 字段**，并拒绝未知键，所以无法填写这些配置。
只有代理 URL 为 `ssl://`、`tls://`、`mqtts://` 或 `wss://` 时才隐式启用 TLS。
连接随后根据公共信任库和 URL 中的主机名进行验证，无法提供 CA、客户端证书或验证设置。

两个 AWS 连接器有意要求静态访问密钥，**不会**退回使用所在 Pod 的环境 IAM 身份。
这种隔离保证不会借用平台自身的云身份来替租户调用。

每个连接器目标都会在连接建立时检查。如果解析到私有地址或云元数据地址，就会被拒绝，
除非运维人员明确允许了该地址；参见[连接器可以向哪里发送](../concepts/outbound-connectors.md#destinations)。

:::warning Google Pub/Sub 连接器会被拒绝，而不是被接受后永不发送
`gcp_pubsub` 是可识别的连接器类型，但本版本**没有投递实现**。创建该类型的连接器、将连接器更新为该类型或发布它，都会被拒绝，错误代码为 `UNSUPPORTED`。
早期版本已存储的该类型连接器，如果有 `publish` 指向它，仍会因不受支持而进入死信；它可识别，但不能执行，不会无声丢弃。
将来发布此能力时，它会像 AWS 连接器一样使用存储在连接器上的凭据认证，而不会使用 Pod 身份。
:::

`updateConnector` 会拒绝过时的 `expectedUpdatedAt`，并将 `errors[*].extensions.code` 设为 `STALE_WRITE`。不会写入任何内容；消息仍为 "connector was modified by another writer; reload and try again"。此代码并非连接器专用：所有服务中的每一次过时写入都会携带它，仪表盘也包括在内。`CONFLICT` 仍表示唯一值冲突。请根据代码而非消息文本分类。控制台会保留未保存的编辑，并显示本地化提示：重新加载前先复制这些编辑，然后重新应用并重试保存。

与连接器不同，[通知渠道](../guides/notification-channels.md) 通过 SMTP 和 webhook 联系人，而不是系统。

## 尚不可用 {#not-available}

明确列出以下能力，是因为从平台外部看来，“没有列在上面”和“询问后明确答复不支持”看起来一样，
但只有前者可能值得等待。

| | |
| --- | --- |
| WebSocket 设备接入 | 尚不可用。[简介](../intro.md) 中列为计划能力。 |
| LwM2M 之外的 CoAP | 尚不可用。CoAP 只能通过 [LwM2M](../concepts/lwm2m.md) 接入平台。 |
| 通过 LwM2M 注册或续期客户端证书 | 尚不可用。LwM2M 设备可以使用已注册的证书认证：参见[使用客户端证书的 LwM2M 设备](../deployment/edge-services.md#lwm2m-certificates)。 |
| HTTP 上的客户端证书 | 仅限事件，使用默认关闭的[独立 HTTPS 地址](../guides/device-x509.md#https)（预览）。HTTP 上的其他一切仍使用令牌或基本凭据。 |
| 使用原始 NATS 作为设备传输 | 尚不可用。设备凭据授权的是 MQTT 连接，没有 NATS 原生设备客户端。 |
| Sparkplug 命令出口（`DCMD`） | 来源启用后可用，以节点上报该值而非应答来确认，因为 Sparkplug 没有应答机制；参见[上文](#sparkplug-b)。 |
| 工业现场总线协议：OPC-UA、Modbus、BACnet | 不作为平台传输提供。受支持的形态是在工厂网络中部署本地网关，通过 MQTT 或 HTTP 转发。对于 **Modbus TCP** 和 **OPC UA**，`dc-edge-agent` 可以充当该网关：它[读取寄存器和节点](../deployment/edge-services.md#read-equipment)（预览，默认关闭，只读），在 WAN 中断时持久暂存，并通过 MQTT 转发。对于 BACnet 和串行 Modbus，**项目发布的任何组件都不支持**；协议转换由你提供。 |
