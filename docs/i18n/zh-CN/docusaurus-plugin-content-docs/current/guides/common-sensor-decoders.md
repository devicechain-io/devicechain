---
sidebar_position: 3.85
title: 常见传感器的解码器
---

# 常见传感器的解码器 {#common-sensor-decoders}

DeviceChain 仓库的 [`examples/decoders`](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders) 中提供了常见 LoRaWAN 传感器的现成[载荷解码器](./payload-decoders.md)。每个解码器都是依据厂商公开的数据手册或用户手册编写的，并由平台自身的解码引擎用测试帧运行验证。

:::note 请用你的设备核对
厂商可能随固件版本或硬件变体改变帧布局。在依赖这些读数之前，请把最初几条真实上行与设备应当上报的内容进行比较。DeviceChain 与这些厂商均无隶属或认可关系；厂商名称仅用于说明每个解码器的适用对象。
:::

## 解码器列表 {#devices}

| 设备 | 传感器 | 指标 | 解码器 |
| --- | --- | --- | --- |
| Dragino LHT65N | 温湿度 | `temperature`, `humidity`, `probe_temperature` (°C, %), `battery` (V) | [文件](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/dragino-lht65n) |
| Decentlab DL-SHT35 | 温湿度 | `temperature` (°C), `humidity` (%), `battery` (V) | [文件](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/decentlab-dl-sht35) |
| Decentlab DL-LP8P | CO2 | `co2`, `co2_filtered` (ppm), `temperature`, `barometer_temperature` (°C), `humidity` (%), `air_pressure` (Pa), `battery` (V) | [文件](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/decentlab-dl-lp8p) |
| Browan TBDW100 | 门磁 | `door_open`, `event_count`, `minutes_since_event` (min), `temperature` (°C), `battery` (V) | [文件](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/browan-tbdw100) |
| Dragino LDS02 | 门磁 | `door_open`, `open_count`, `last_open_duration` (min), `battery` (V) | [文件](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/dragino-lds02) |
| Netvox R311A | 门磁 | `door_open`, `battery` (V), `battery_low` | [文件](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/netvox-r311a) |
| Browan TBWL100 | 漏水 | `leak`, `temperature`, `board_temperature` (°C), `humidity` (%), `battery` (V) | [文件](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/browan-tbwl100) |
| Dragino LWL02 | 漏水 | `leak`, `leak_alarm`, `leak_count`, `last_leak_duration` (min), `battery` (V) | [文件](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/dragino-lwl02) |
| Dragino LSE01 | 土壤 | `soil_moisture` (%), `soil_temperature` (°C), `soil_conductivity` (µS/cm), `battery` (V) | [文件](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/dragino-lse01) |
| Netvox R809A | 电能计量 | `switch_on`, `over_current`, `surge_current`, `voltage` (V), `current` (mA), `power` (W), `energy` (Wh) | [文件](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/netvox-r809a) |
| Browan TBOL100 | GPS 定位器 | `latitude`, `longitude` (°), `position_accuracy` (m), `gnss_fix`, `button_pressed`, `temperature` (°C), `battery` (V), `battery_level` (%) | [文件](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/browan-tbol100) |
| Browan TBMS100 | 移动与占用 | `occupied`, `event_count`, `minutes_since_event` (min), `temperature` (°C), `battery` (V) | [文件](https://github.com/devicechain-io/devicechain/tree/main/examples/decoders/browan-tbms100) |

每个文件夹包含 `decoder.json`（带测试向量的解码器文档）和 `metadata.json`（需要声明的指标及其类型和单位、fPort、数据手册链接、备注，以及每个向量的帧是印在数据手册中还是依据字节表构造的）。`metadata.json` 中的单位是 [UCUM](https://ucum.org) 代码，例如 `Cel`。

## 使用解码器 {#use}

1. 在[设备配置文件](../user-guide/device-types-and-profiles.md)上，声明解码器 `metadata.json` 中列出的每个指标，键、类型和单位与其一致。只要解码器写入的某个指标尚未声明，保存就会被拒绝。
2. 打开配置文件的 **Decoder** 选项卡，选择**导入解码器**。粘贴 `decoder.json` 的内容，或选择该文件，然后选择**导入**。对话框会指出无法导入的内容，以及配置文件尚未声明的指标。解码器会填入选项卡中的行和测试向量，并替换原有内容。选择**保存解码器**：在此之前不会存储任何内容。

   如果要用脚本发送文档，请用有设备编辑权限的令牌通过 [GraphQL](./payload-decoders.md#graphql) 发送：

   ```bash
   # HOST, TOKEN (a tenant access token) and PROFILE (the device profile's token) are yours.
   jq -n --arg token "$PROFILE" \
     --rawfile document examples/decoders/dragino-lht65n/decoder.json \
     '{query: "mutation($token: String!, $document: String!) { setDeviceProfileDecoder(profileToken: $token, document: $document) { token } }",
       variables: {token: $token, document: $document}}' |
   curl -sS "https://$HOST/api/device-management/graphql" \
     -H "Authorization: Bearer $TOKEN" \
     -H "Content-Type: application/json" \
     -d @-
   ```

3. 在 **Decoder** 选项卡中，解码器会以可编辑的行显示，每个测试向量都会标明通过或失败。
4. 在 **Test**（测试）面板中选择 **Frame**（帧），粘贴你设备的一帧（十六进制或 base64），设置它的 `fPort` 后运行。不会存储任何内容。请把读数与设备应当上报的内容核对。
5. **发布**配置文件。此后[入站集成](./inbound-integrations.md)的实时上行就会用它解码。

较短的解码器也可以手工抄到选项卡中：输入选择 **Binary frame**（二进制帧），然后添加每个分段的条件、以 **Expression**（表达式）行表示的各行，以及共享值。

指定了端口的解码器会**忽略**其他端口的上行，设备通常用这些端口发送状态或配置消息。预期端口上、解码器不认识其布局的帧会以 `no_section` 失败，并记录为失败事件。

## 贡献解码器 {#contribute}

1. 依据厂商的数据手册或用户手册自己编写解码器。不要复制或翻译已有的解码器：它有自己的许可证。
2. 添加 `examples/decoders/<厂商>-<型号>/`，包含 `decoder.json` 和 `metadata.json`，格式与现有文件夹一致。
3. 提供测试向量：数据手册印有的帧就用它，否则依据字节表构造，并注明来源。覆盖负值以及数据手册定义的任何“无传感器”值。每个指标至少要有一个向量期望它。
4. 在 `backend/core` 中运行检查：`go test ./payloaddecode/ -run ExampleDecoder`。

解码器语言没有循环，因此无法用它编写由数量不定、顺序任意的通道组成的格式。发送 [Cayenne LPP](./payload-decoders.md#example-lpp) 的设备不需要本库中的解码器。
