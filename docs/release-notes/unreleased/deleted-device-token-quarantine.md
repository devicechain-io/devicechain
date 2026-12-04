---
section: before-upgrade
---

## en

- **A deleted device's token stays quarantined until in-flight traffic has drained.** The wait follows the ingest streams' retention and can last up to about 21 days by default. A `TOKEN_QUARANTINED` refusal may omit the retry time while retention is being verified. To reuse the token sooner, an operator with `device:write` can read `deletionGeneration` from `deviceTokenQuarantine` and pass it with `overrideQuarantine: true` to `createDevice`, or run `dcctl device recover-token <token> --device-type <type-token> --deletion-generation <id>`. Recovery is audited and still requires any MQTT drain to finish.
- **Known limitation.** After explicit token recovery, an inventory report the deleted device sent before deletion can still update the new device's OTA inventory. Recover the token only after the old device has stopped reporting.

## es

- **El token de un dispositivo eliminado queda en cuarentena hasta que se procese el tráfico pendiente.** La espera depende de la retención de los flujos de ingesta y puede durar hasta unos 21 días con los valores predeterminados. El rechazo `TOKEN_QUARANTINED` puede llegar sin una hora de reintento mientras se verifica la retención. Para reutilizar el token antes, un operador con `device:write` puede consultar `deletionGeneration` en `deviceTokenQuarantine` y pasarlo a `createDevice` con `overrideQuarantine: true`, o ejecutar `dcctl device recover-token <token> --device-type <type-token> --deletion-generation <id>`. La recuperación se registra en la auditoría y requiere que se vacíe la cola MQTT si hay una pendiente.
- **Limitación conocida.** Tras una recuperación explícita del token, un informe de inventario que el dispositivo eliminado envió antes de su eliminación aún puede actualizar el inventario OTA del dispositivo nuevo. Recupera el token solo cuando el dispositivo anterior haya dejado de enviar informes.

## zh-CN

- **已删除设备的令牌会保持隔离，直到在途流量处理完毕。** 等待时间取决于摄取流的保留设置，默认最长约 21 天。验证保留设置期间，`TOKEN_QUARANTINED` 拒绝响应可能不包含可重试的时间。如需提前重用令牌，拥有 `device:write` 权限的操作员可从 `deviceTokenQuarantine` 查询 `deletionGeneration`，将其与 `overrideQuarantine: true` 一起传给 `createDevice`，或运行 `dcctl device recover-token <token> --device-type <type-token> --deletion-generation <id>`。恢复操作会记入审计日志，仍需等待 MQTT 队列中的消息处理完毕。
- **已知限制。** 显式恢复令牌后，已删除设备在删除前发送的库存报告仍可能更新新设备的 OTA 库存。请等旧设备停止上报后再恢复令牌。
