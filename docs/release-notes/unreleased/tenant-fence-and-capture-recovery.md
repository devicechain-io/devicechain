---
section: whats-new
---

## en

- **Tenant deletion and event capture.** If a rollback restores a tenant's deletion fence, the service now refuses subsequent writes for that tenant in the same transaction. If JetStream times out while creating a stream during a retention change, the migration stops if the replacement’s starting sequence or subjects differ from the request. This helps prevent missed events and false duplicates.

## es

- **Eliminación de inquilinos y captura de eventos.** Si una reversión restablece el bloqueo de escritura por eliminación de un inquilino, el servicio ahora rechaza las escrituras posteriores para ese inquilino en la misma transacción. Si se agota el tiempo de espera al crear un flujo durante un cambio de retención, la migración se detiene si el número de secuencia inicial o los temas del nuevo flujo difieren de los solicitados. Así se evita perder eventos o descartarlos por error como duplicados.

## zh-CN

- **租户删除与事件捕获。** 如果回滚恢复了租户删除期间的写入限制，服务现在会拒绝同一事务中对该租户的后续写入。在更改保留策略时，如果创建流的请求未收到 JetStream 的回复，且新流的起始序列号或主题与请求不符，迁移将停止，以免遗漏事件或将新事件误判为重复事件。
