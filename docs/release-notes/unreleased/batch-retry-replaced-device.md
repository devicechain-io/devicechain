---
section: whats-new
---

## en

- **A batch or campaign retry no longer reaches a replacement device.** If a device was deleted after the original batch and its token was later given to another device, a retry now refuses that token with `RETRY_NOT_ELIGIBLE` instead of sending the old command to the new device. With `allowPartial`, the other devices are still retried. To command the new device, send a new batch.

## es

- **El reintento de un lote o de una campaña ya no llega a un dispositivo de reemplazo.** Si un dispositivo se eliminó después del lote original y su token se asignó más tarde a otro dispositivo, el reintento ahora rechaza ese token con `RETRY_NOT_ELIGIBLE` en lugar de enviar el comando antiguo al dispositivo nuevo. Con `allowPartial`, los demás dispositivos se reintentan igualmente. Para enviar el comando al dispositivo nuevo, cree un lote nuevo.

## zh-CN

- **批次或活动（campaign）的重试不再发送到替换设备。** 如果某设备在原批次之后被删除，且其令牌后来分配给了另一台设备，重试现在会以 `RETRY_NOT_ELIGIBLE` 拒绝该令牌，而不会把旧命令发送给新设备。启用 `allowPartial` 时，其他设备仍会重试。要向新设备发送命令，请创建新批次。
