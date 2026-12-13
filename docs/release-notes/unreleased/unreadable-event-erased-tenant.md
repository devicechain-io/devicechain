---
section: whats-new
---

## en

- **Unreadable events and deleted tenants.** event-management no longer reports an unreadable event for a tenant whose data it has erased, so no copy of that event's bytes reaches the failed-events stream after the tenant is deleted. If the tenant's deletion state cannot be read when an unreadable event arrives, for example during a database outage, the failure is still recorded but without the event's bytes, and its message says the payload was not retained. Readable events are stored as before.

## es

- **Eventos ilegibles e inquilinos eliminados.** event-management ya no informa de un evento ilegible de un inquilino cuyos datos ha borrado, de modo que ninguna copia de los bytes de ese evento llega al flujo de eventos fallidos después de eliminar el inquilino. Si no se puede leer el estado de eliminación del inquilino cuando llega un evento ilegible, por ejemplo durante una caída de la base de datos, el fallo se sigue registrando, pero sin los bytes del evento, y su mensaje indica que no se conservó la carga útil. Los eventos legibles se almacenan como antes.

## zh-CN

- **无法读取的事件与已删除的租户。** 对于数据已被清除的租户，event-management 不再报告其无法读取的事件，因此租户删除后，此类事件的字节不会再进入失败事件流。如果在无法读取的事件到达时读取不到该租户的删除状态（例如数据库故障期间），系统仍会记录该失败，但不包含事件字节，其消息会说明未保留负载。可读取的事件照常存储。
