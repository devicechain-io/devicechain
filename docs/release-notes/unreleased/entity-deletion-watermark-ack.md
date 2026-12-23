---
section: whats-new
---

## en

- **Event anchor cleanup after entity deletion.** Event Management acknowledges a deletion after saving its cleanup cutoff and scheduling a follow-up sweep. If every delivery attempt fails before that point, the broker records a dead letter and counts the failure. Replaying the retained deletion cleans up anchors from the old entity and preserves those associated with the replacement.

## es

- **Limpieza de anclajes de eventos tras eliminar una entidad.** Event Management confirma la eliminación después de guardar la hora de corte de la limpieza y programar una revisión posterior. Si todos los intentos de entrega fallan antes de ese punto, el bróker registra el mensaje en la cola de mensajes fallidos y contabiliza el fallo. Volver a procesar la eliminación guardada limpia los anclajes de la entidad anterior y conserva los de la entidad que la reemplazó.

## zh-CN

- **删除实体后的事件锚点清理。** 事件管理服务在保存清理截止时间并安排后续扫描后确认删除消息。如果在此之前所有投递尝试均失败，消息代理会记录死信并计入失败指标。重放保留的删除消息会清理旧实体的锚点，并保留替代实体的锚点。
