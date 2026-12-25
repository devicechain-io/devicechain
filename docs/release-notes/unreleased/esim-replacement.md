---
section: before-upgrade
order: 77
---

## en

- **eSIM reports for hardware that was replaced before the upgrade.** After the upgrade, reconnect the new unit and send its eSIM inventory again. If you saved the latest `replacement.id`, append `~{replacementId}` to its report topic and the unit is identified at once. On the usual topic, publish at QoS 0 or 1 more than 13 hours after the replacement, or after the last credential of the earlier hardware was disabled, deleted or moved, whichever is later. Reports refused for this reason count under `replaced_unit` and go to the device's dead-letter stream.

## es

- **Informes de eSIM de equipos sustituidos antes de actualizar.** Después de actualizar, vuelve a conectar la unidad nueva y reenvía su inventario de eSIM. Si guardaste el último `replacement.id`, añade `~{replacementId}` al tema de informes y la unidad se identifica de inmediato. En el tema habitual, publica con QoS 0 o 1 cuando hayan pasado más de 13 horas desde la sustitución o desde que se deshabilitó, eliminó o trasladó la última credencial del equipo anterior, lo que ocurra más tarde. Los informes rechazados por este motivo se cuentan como `replaced_unit` y se envían al flujo de mensajes fallidos del dispositivo.

## zh-CN

- **升级前已更换硬件的 eSIM 上报。** 升级后，请重新连接新设备并重新上报其 eSIM 清单。如果保存了最近一次更换的 `replacement.id`，请在上报主题末尾加上 `~{replacementId}`，即可立即识别新设备。使用常规主题时，请以 QoS 0 或 1 发布，并从更换时间与旧硬件最后一个凭据被停用、删除或转移的时间中取较晚者，等待超过 13 小时。因此被拒绝的上报计入 `replaced_unit`，并发送到该设备的死信流。
