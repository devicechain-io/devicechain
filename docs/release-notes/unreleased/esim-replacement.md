---
section: before-upgrade
---

## en

- **eSIM reports for hardware replaced before the upgrade.** Once every replica has upgraded, reconnect the incoming unit and resend its eSIM inventory. If you saved the latest `replacement.id`, append `~{replacementId}` to its report topic to identify the unit immediately. On the usual topic, publish at QoS 0 or 1 more than 13 hours after the swap or after the last enabled credential from earlier hardware was disabled, deleted or moved, whichever happened later. The usual topic requires a broker record of the original publish time and stays blocked while any earlier hardware credential is enabled. Reports refused for this reason count under `replaced_unit` and go to the device’s dead-letter stream.

## es

- **Informes de eSIM para equipos sustituidos antes de actualizar.** Cuando se hayan actualizado todas las réplicas, vuelva a conectar la unidad nueva y reenvíe su inventario de eSIM. Si guardó el último `replacement.id`, añada `~{replacementId}` al tema de informes para identificar la unidad de inmediato. En el tema habitual, publique con QoS 0 o 1 cuando hayan pasado más de 13 horas desde la sustitución o desde que se deshabilitó, eliminó o trasladó la última credencial habilitada de un equipo anterior, lo que haya ocurrido más tarde. El tema habitual requiere que el broker tenga registrada la hora original de publicación y sigue bloqueado mientras haya alguna credencial habilitada de un equipo anterior. Los informes rechazados por este motivo se cuentan como `replaced_unit` y se envían al flujo de mensajes fallidos del dispositivo.

## zh-CN

- **升级前已更换硬件的 eSIM 报告。** 所有副本升级后，请重新连接新设备并重新上报 eSIM 清单。如果保存了最近一次更换的 `replacement.id`，请在报告主题末尾加上 `~{replacementId}`，即可立即识别新设备。使用常规主题时，请以 QoS 0 或 1 发布，并从更换时间与旧硬件最后一个已启用凭据被停用、删除或转移的时间中取较晚者，等待超过 13 小时。常规主题要求消息代理能证明原始发布时间，且只要仍有旧硬件凭据处于启用状态，该主题就会继续拒收。因此被拒绝的报告计入 `replaced_unit`，并发送到该设备的死信流。
