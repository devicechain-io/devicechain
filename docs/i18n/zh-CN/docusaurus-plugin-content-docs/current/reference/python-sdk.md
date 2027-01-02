---
sidebar_position: 4.5
title: Python 设备 SDK
---

# Python 设备 SDK {#python-device-sdk}

:::note 此功能处于预览阶段
Python SDK 的 API 可能在次要版本中变更，且不受版本策略约束。
:::

使用 Python 3.10 或更高版本，即可让单台设备通过启用 TLS 的 MQTT 3.1.1 连接发送事件并响应命令。
从 v2.3 起，你可以从 PyPI 安装 SDK。该软件包包含类型信息，安装时会一并安装 `paho-mqtt`。

```sh
python -m pip install devicechain-device
```

只有加上 `--pre`，pip 才会安装候选版本。如需从源码安装：

```sh
git clone https://github.com/devicechain-io/devicechain.git
python -m pip install ./devicechain/sdks/python
```

## 已验证的内容 {#checked}

该 SDK 已在 Python 3.10 和 3.15 上针对默认安装的 DeviceChain v2.2.0 实例运行过，分别使用访问令牌和
X.509 证书各运行一次。每次运行都成功存储了一个事件，并完成了一条命令及其回复；删除代理服务器的 Pod 后，
每个连接都能自行恢复。使用错误的访问令牌或错误的 CA 时无法建立连接。

## 连接并发送事件 {#connect}

请使用命令通道为 `PUBLISH` 的测试设备。将 `DEVICECHAIN_MQTT_HOST` 设为代理服务器证书上的主机名，
将 `DEVICECHAIN_ACCESS_TOKEN` 设为设备的访问令牌。如果使用私有 CA，请将 `DEVICECHAIN_CA_FILE`
设为其 PEM 文件的路径。将 `inst`、`acme` 和 `sensor-001` 分别替换为实例 ID、租户和设备令牌。

此示例发送三个测试事件，其中包含一条警报，然后在一分钟内处理收到的命令。

```python
import os
from threading import Event

from devicechain import Alert, Command, DeviceClient, Location, Measurements, Outcome


def handle(command: Command) -> Outcome:
    if command.name == "ping":
        return Outcome(True, payload={"status": "online"})
    return Outcome(False, error="unsupported command")


with DeviceClient(
    os.environ["DEVICECHAIN_MQTT_HOST"], "inst", "acme", "sensor-001",
    access_token=os.environ["DEVICECHAIN_ACCESS_TOKEN"],
    ca_file=os.getenv("DEVICECHAIN_CA_FILE"),
    on_command=handle,
) as device:
    device.publish_event(Measurements({"temperature": 21.5}))
    device.publish_event(Location(33.749, -84.388, speed=0))
    device.publish_event(Alert("overheat", level=3, message="hot", source="s1"))
    Event().wait(60)
```

SDK 默认端口为 `1883`；Helm chart 的 Gateway 和 LoadBalancer 在 `8883` 上提供 MQTT over TLS，通过它们连接时请传入 `port=8883`。SDK 会检查主机名。未指定 `ca_file` 时，SDK 使用系统信任的根证书。
对于[使用证书的设备](../guides/device-x509.md)，请将 `access_token=...` 替换为
`cert_file="device.pem", key_file="device-key.pem"`。如果私钥已加密，请通过 `key_password` 提供密码。

客户端 ID 为 `instance:tenant:device`。使用相同 ID 建立第二个连接时，第一个连接会断开。
要同时保留两个连接，请为第二个连接指定固定的 `discriminator`，例如 `"rx"`。同一设备的所有客户端订阅同一个命令主题，一次下发可能同时运行两个处理程序。请让第二个客户端只负责发布，或确保处理程序幂等。SDK 仅在建立连接时发送凭据。

## 事件投递 {#events}

`publish_event` 接受 `Measurements`、`Location`、`Alert` 或 `NewRelationship`。
例如，`device.publish_event(NewRelationship("member", "group", "building-7-sensors"))`
请求加入已有的组。SDK 将测量值和坐标编码为字符串，将警报级别编码为整数。
详见[事件字段和限制](./device-protocol.md#device-event)。

`publish_event` 正常返回表示代理服务器已确认收到 QoS 1 消息。平台仍有可能无法摄取该事件。
SDK 默认生成唯一的 `altId` 和 UTC 时间戳。如果应用需要重试，请从首次发送起使用相同的
`alt_id` 和带时区的 `occurred_time`，以便平台识别重复事件。

平台会拒绝发生时间早于接收时间 366 天以上的读数，而此时代理服务器可能已经确认了发布。因此，当 `occurred_time` 早于 `MAX_EVENT_AGE`（366 天减 1 小时）时，`publish_event` 会抛出 `ValueError`。请在该期限之前清空离线队列和回填数据。

## 命令和重连 {#commands}

调用 `connect()` 或进入上下文时，SDK 会等待代理服务器批准命令订阅。默认超时时间为 30 秒。连接被拒绝时会抛出 `ConnectionError`。如果在超时时间内未能建立连接（例如 CA 或主机名错误），`TimeoutError` 会指出最后一次失败的尝试。
断开连接后，客户端按指数退避策略重试，等待时间从 1 秒逐步增加到 60 秒。
调用 `wait_ready()` 可等待代理服务器再次批准订阅。若在 `ready` 为假时发布事件，SDK 会抛出 `ConnectionError`。

工作线程按顺序调用 `on_command`，每次处理一条命令。请在操作完成后返回 `Outcome`。
若处理函数抛出异常，SDK 会回复执行失败。`command.payload` 中的非整数数字以 `decimal.Decimal` 形式传入，不会丢失位数；整数保持精确的 `int`。`str` 类型的结果负载会作为字面字符串发送；若要返回结构化数据，请返回 `dict`、`list`、数字或 `bool`。调用 `close()` 时已开始的命令会运行完毕，但不会为其发送响应。SDK 在内存中按命令令牌保存最近 256 条命令的结果，
收到已有缓存结果的命令时，SDK 会用本次投递的新 `dispatchNonce` 回复已保存的结果。排队或运行中的命令再次投递时会合并为一次，唯一的回复携带最新的 `dispatchNonce`。请确保设备重启后重复执行操作仍具有幂等性。设备可能会错过离线期间发送的命令。

退出上下文时，SDK 会调用 `close()`，停止重连并丢弃排队的命令。
如果处理函数在五秒后仍未结束，它可能会继续运行，但不会发送响应。
有关通过 HTTP 拉取命令或管理配置的信息，请参阅[设备协议](./device-protocol.md#topics)。
