---
section: whats-new
order: 742
---

## en

- **A reused token no longer leads to the wrong record.** If a record is deleted and another one is created with the same token while a request is in flight, the request now leaves the new record alone.
  - A slower delete of a type, a maintenance window, or a notification channel or policy answers `false`. An edit of an inbound integration or a provisioning profile answers `NOT_FOUND`.
  - A retried batch or campaign refuses the reused device token with `RETRY_NOT_ELIGIBLE` instead of sending the old command to the new device. With `allowPartial`, the other devices are still retried.
  - Event lists, measurement summaries and calculated metric previews return the data of one device only. A recreated integration does not inherit frame samples, and event cleanup keeps what belongs to the new record.

## es

- **Un token reutilizado ya no lleva al registro equivocado.** Si se elimina un registro y se crea otro con el mismo token mientras una solicitud está en curso, la solicitud deja intacto el registro nuevo.
  - La eliminación más lenta de un tipo, una ventana de mantenimiento o un canal o una política de notificación responde `false`. La edición de una integración de entrada o de un perfil de aprovisionamiento responde `NOT_FOUND`.
  - El reintento de un lote o de una campaña rechaza el token de dispositivo reutilizado con `RETRY_NOT_ELIGIBLE` en lugar de enviar el comando antiguo al dispositivo nuevo. Con `allowPartial`, los demás dispositivos se reintentan igualmente.
  - Las listas de eventos, los resúmenes de mediciones y las vistas previas de métricas calculadas devuelven los datos de un solo dispositivo. Una integración que se vuelve a crear no hereda muestras de tramas, y la limpieza de eventos conserva lo que pertenece al registro nuevo.

## zh-CN

- **重用令牌不再导致操作错误的记录。** 如果在请求处理期间，某条记录被删除并使用同一令牌创建了另一条记录，该请求现在不会影响新记录。
  - 较慢的类型、维护窗口、通知渠道或通知策略删除请求会返回 `false`。编辑入站集成或预配配置文件会返回 `NOT_FOUND`。
  - 重试批次或活动时，会以 `RETRY_NOT_ELIGIBLE` 拒绝被重用的设备令牌，而不会把旧命令发送给新设备。启用 `allowPartial` 时，其他设备仍会重试。
  - 事件列表、测量汇总和计算指标预览只返回同一台设备的数据。重新创建的集成不会继承帧样本，事件清理会保留属于新记录的内容。
