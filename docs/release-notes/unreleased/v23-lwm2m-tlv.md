---
section: whats-new
---

## en

- **LwM2M temperature readings in TLV (Preview).** Upgrade every ingest replica first. In a second `dcctl upgrade`, supply the `--lwm2m-identities` file with `"previewTelemetryFormat": "tlv"` on the device’s entry to read Sensor Value (5700) from Temperature instances (3303). This limits each CoAP body for that identity to 64 KiB. Other identities keep SenML-JSON by default. Remove the field before reverting to an older binary.

## es

- **Lecturas de temperatura LwM2M en TLV (vista previa).** Primero actualiza todas las réplicas del servicio de ingesta. En una segunda ejecución de `dcctl upgrade`, pasa el archivo de `--lwm2m-identities` con `"previewTelemetryFormat": "tlv"` en la entrada del dispositivo para leer el valor del sensor (5700) de las instancias de temperatura (3303). Cada cuerpo CoAP de esa identidad queda limitado a 64 KiB. Las demás identidades usan SenML-JSON de forma predeterminada. Elimina el campo antes de volver a una versión anterior.

## zh-CN

- **以 TLV 格式接收 LwM2M 温度读数（预览）。** 先升级所有接入服务副本。然后在身份文件中为指定设备添加 `"previewTelemetryFormat": "tlv"`，再用 `dcctl upgrade --lwm2m-identities` 提交该文件，即可读取温度对象（3303）各实例的传感器值（5700）。该身份的每个 CoAP 消息体上限为 64 KiB。其他身份默认沿用 SenML-JSON。回退到旧版本前请先删除此字段。
