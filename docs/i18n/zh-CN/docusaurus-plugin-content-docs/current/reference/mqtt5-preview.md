---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
sidebar_position: 5.1
title: MQTT 5 预览版监听器
---

# MQTT 5 预览版监听器

DeviceChain v1.12 提供可选启用的 MQTT 5 预览版，使用独立的 Service 和端口。MQTT 3.1.1 设备可以继续通过原有端点连接 NATS 网关。

## 启用监听器

将以下内容添加到实例的 values 文件，并保留已有的其他设置。

```yaml
mqtt5Preview:
  enabled: true
```

新建实例时，向 `dcctl bootstrap <provider> <instance>` 传入 `--values preview-values.yaml`。对于正在运行的实例，将相同参数传给 `dcctl upgrade <provider> <instance>`。升级时需要应用消息代理配置。dcctl 会为监听器配置专用凭据，并在 device-management 中添加授权订阅。

Service 名为 `dc-mqtt5-frontend`，位于实例命名空间内。未启用 TLS 时，内部端口为 **1884**。启用 TLS 后，端口为 **8884**。如需向集群外开放监听器，请在实例命名空间内创建 Kubernetes TLS Secret，其中应包含与设备所连接主机名匹配的证书链和私钥。将 `mqtt5Preview.exposure` 设为 `loadbalancer`，并将 Secret 名称填入 `mqtt5Preview.tlsSecretName`。监听器在 **8884** 端口终止 TLS。请配置客户端验证证书和主机名。内部 Service 也可以通过指定 Secret 启用 TLS。

若要关闭预览版，请将实例 values 文件中的 `mqtt5Preview.enabled` 设为 `false`，然后运行完整的 `dcctl upgrade`。

## 协议支持

使用已有的访问令牌或 MQTT 用户名和密码连接，并使用分配给设备的客户端 ID。监听器会依据设备的授权检查每次发布和订阅。它支持 QoS 0 和 1、实时下行、授权范围内的通配符过滤器、No Local 和订阅标识符。监听器遵守客户端对 QoS 1 下行设置的 Receive Maximum，以及客户端设置的 Maximum Packet Size。路由消息时会转发 Response Topic、Correlation Data、User Properties、Content Type 和 Payload Format Indicator。上行 QoS 1 消息由消息流确认后，监听器才会发送成功的 PUBACK。

| 请求或状态 | 结果 |
| --- | --- |
| 凭据无效、客户端 ID 不匹配或使用 X.509 设备认证 | CONNACK `0x87`（未授权） |
| 客户端 ID 为空 | CONNACK `0x85`（客户端标识符无效） |
| 授权服务不可用 | CONNACK `0x88`（服务器不可用） |
| 遗嘱消息（Will） | CONNACK `0x83`（实现特定错误） |
| 增强认证 | CONNACK 或 DISCONNECT `0x8C`（认证方法无效） |
| 请求持久会话 | CONNACK 将 Session Expiry Interval 设为零。Session Present 始终为 false。 |
| QoS 2 PUBLISH、保留 PUBLISH 或主题别名 | 分别返回 DISCONNECT `0x9B`、`0x9A` 或 `0x94` |
| 发布超出授权范围或主题名称无效 | QoS 1 返回 PUBACK，QoS 0 返回 DISCONNECT。原因码分别为 `0x87` 或 `0x90`。 |
| 共享订阅、过滤器超出授权范围或过滤器无效 | 对相应过滤器分别返回 SUBACK `0x9E`、`0x87` 或 `0x8F` |
| 上行 QoS 1 消息因消息流已满被拒绝，或因其他原因未获得消息流确认 | 分别返回 PUBACK `0x97`（超出配额）或 `0x80`（未指定错误） |
| 报文超出监听器的 Maximum Packet Size，或超出监听器的 Receive Maximum | 分别返回 DISCONNECT `0x95`（报文过大）或 `0x93`（超出接收上限） |
| 向此监听器发送 MQTT 3.1.1 CONNECT | MQTT 3.1.1 CONNACK 返回码 `0x01`（不支持的协议版本） |
| 连接授权到期或服务器关闭 | 分别返回 DISCONNECT `0xA0` 或 `0x8B` |

监听器公布的最大 QoS 为 1，并为符合条件的订阅授予最高 QoS 1。下行消息实时传送，每次连接都从空订阅集开始。设备仍可通过 MQTT 3.1.1 网关使用 X.509 认证。
