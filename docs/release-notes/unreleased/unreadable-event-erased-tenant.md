---
section: whats-new
---

## en

- **Unreadable events and deleted tenants.** Updated event-management pods check the tenant's erasure state before reporting an unreadable event. If the tenant is already fenced, they discard the event without archiving it. If the state cannot be read, for example during a database outage, the failure is still recorded but without the event's bytes, and its message says the payload was not retained. Reports already queued, and reports processed by older pods during the upgrade, are outside this protection. Readable events are stored as before.

## es

- **Eventos ilegibles e inquilinos eliminados.** Los pods de event-management actualizados comprueban el estado de borrado del inquilino antes de informar de un evento ilegible. Si el inquilino ya está bloqueado, descartan el evento sin archivarlo. Si no se puede leer ese estado, por ejemplo durante una caída de la base de datos, el fallo se sigue registrando, pero sin los bytes del evento, y su mensaje indica que no se conservó la carga útil. Los informes que ya estaban en cola y los procesados por pods anteriores durante la actualización quedan fuera de esta protección. Los eventos legibles se almacenan como antes.

## zh-CN

- **无法读取的事件与已删除的租户。** 升级后的 event-management Pod 会在报告无法读取的事件之前检查租户的清除状态。如果该租户已被围栏隔离，它们会丢弃该事件而不归档。如果读取不到该状态（例如数据库故障期间），系统仍会记录该失败，但不包含事件字节，其消息会说明未保留负载。已在队列中的报告，以及升级期间由旧版 Pod 处理的报告，不在此保护范围内。可读取的事件照常存储。
