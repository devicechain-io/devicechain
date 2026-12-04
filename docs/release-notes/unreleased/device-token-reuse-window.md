---
section: before-upgrade
---

## en

- **Recreating a device with a deleted device's token waits for that device's traffic to drain.** After a device is deleted, creating, importing or automatically registering a device with the same token is refused with `TOKEN_QUARANTINED` until the platform has confirmed that no message sent for the deleted device is still queued. The platform ends the wait as soon as it can confirm the queues have drained, usually within minutes. When it cannot confirm that, the wait lasts until the ingest streams' retention has passed, about 21 days with the default retention settings; the time in the refusal is that worst case. To reuse the token sooner, an operator with `device:write` reads `deletionGeneration` from `deviceTokenQuarantine` and passes it with `overrideQuarantine: true` to `createDevice`, or runs `dcctl device recover-token <token> --device-type <type-token> --deletion-generation <id>`. The override is audited. If you script delete-and-recreate of the same token, use the override or a new token.

## es

- **Para volver a crear un dispositivo con el token de un dispositivo eliminado, hay que esperar a que se vacíe su tráfico.** Después de eliminar un dispositivo, crear, importar o registrar automáticamente un dispositivo con el mismo token se rechaza con `TOKEN_QUARANTINED` hasta que la plataforma confirma que no queda en cola ningún mensaje enviado para el dispositivo eliminado. La plataforma termina la espera en cuanto puede confirmar que las colas se han vaciado, normalmente en pocos minutos. Si no puede confirmarlo, la espera dura hasta que pasa la retención de los flujos de ingesta, unos 21 días con la configuración de retención predeterminada; la hora que indica el rechazo es ese peor caso. Para reutilizar el token antes, un operador con `device:write` lee `deletionGeneration` de `deviceTokenQuarantine` y lo pasa con `overrideQuarantine: true` a `createDevice`, o ejecuta `dcctl device recover-token <token> --device-type <type-token> --deletion-generation <id>`. La anulación queda registrada en la auditoría. Si sus scripts eliminan y vuelven a crear el mismo token, use la anulación o un token nuevo.

## zh-CN

- **使用已删除设备的令牌重新创建设备时，需要等待该设备的流量处理完毕。** 删除设备后，使用同一令牌创建、导入或自动注册设备会被拒绝并返回 `TOKEN_QUARANTINED`，直到平台确认不再有为已删除设备发送的消息仍在排队。平台一旦确认队列已处理完毕就会结束等待，通常只需几分钟。如果无法确认，等待会持续到摄取流的保留期结束，使用默认保留设置时约为 21 天；拒绝信息中给出的时间就是这一最坏情况。如需提前重用令牌，拥有 `device:write` 权限的操作员可从 `deviceTokenQuarantine` 读取 `deletionGeneration`，并将其与 `overrideQuarantine: true` 一起传给 `createDevice`，或运行 `dcctl device recover-token <token> --device-type <type-token> --deletion-generation <id>`。该覆盖操作会记入审计日志。如果脚本会删除并重新创建同一令牌，请使用覆盖操作或新令牌。
