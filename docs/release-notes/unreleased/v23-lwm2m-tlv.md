---
section: whats-new
---

## en

- **LwM2M telemetry formats (Preview, off by default).** Upgrade all ingest replicas first. Then set `"previewTelemetryFormat"` on a device’s entry in the `--lwm2m-identities` file in a second `dcctl upgrade`. Use `tlv` for Temperature (3303/5700), `senml-cbor` for SenML-CBOR (112) or `senml-json` for bounded SenML-JSON (110). Both SenML options require base version 10 (the default). CBOR decimal fractions (tag 4) cause the entire pack to be discarded. Each CoAP body for that identity is limited to 64 KiB. Omit the field for default SenML-JSON and remove it before reverting to an older release.

## es

- **Formatos de telemetría LwM2M (vista previa, desactivada por defecto).** Actualiza primero todas las réplicas de ingesta. Después, en una segunda ejecución de `dcctl upgrade`, añade `"previewTelemetryFormat"` a la entrada del dispositivo en el archivo de `--lwm2m-identities`. Usa `tlv` para la temperatura (3303/5700), `senml-cbor` para SenML-CBOR (112) o `senml-json` para SenML-JSON con límites (110). Ambas opciones SenML requieren la versión base 10 (predeterminada). Si hay fracciones decimales CBOR (etiqueta 4), se descarta todo el paquete. Cada cuerpo CoAP de esa identidad se limita a 64 KiB. Omite el campo para usar SenML-JSON por defecto y elimínalo antes de volver a una versión anterior.

## zh-CN

- **LwM2M 遥测格式（预览，默认关闭）。** 先升级所有接入服务副本，再在第二次 `dcctl upgrade` 中，通过 `--lwm2m-identities` 文件为设备条目设置 `"previewTelemetryFormat"`。温度读数（3303/5700）使用 `tlv`，SenML-CBOR（112）使用 `senml-cbor`，有解码限制的 SenML-JSON（110）使用 `senml-json`。两种 SenML 预览格式都要求基础版本为 10（默认值）。如果 CBOR 包含十进制小数（标签 4），服务会丢弃整个数据包。该身份的每个 CoAP 消息体上限为 64 KiB。省略此字段即可沿用默认的 SenML-JSON。回退到旧版本前请先删除此字段。
