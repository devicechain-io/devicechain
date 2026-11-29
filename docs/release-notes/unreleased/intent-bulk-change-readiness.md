---
section: whats-new
---

## en

- **Intent bulk-change readiness query (Preview, internal use).** device-management serves `intentBulkChangeReadiness`, a sixth intent observation query beside the other five: whether a `config.set` bulk change could start in the caller's tenant now, by the conditions start and resume check (this build executes `config.set`, the database enforces the device attribute writer protocol, and the tenant has no orphaned device attribute rows). Like the others it answers only a service token whose subject is the platform's automation service, writes nothing, and is refused with `SEAM_TIMEOUT` or `SEAM_BUSY` rather than answered in part; `ready` is null when the facts could not be read. It is Preview and may change in a minor release; nothing in this release calls it yet.

## es

- **Consulta de disponibilidad de cambios masivos para intenciones (Preview, uso interno).** device-management sirve `intentBulkChangeReadiness`, una sexta consulta de observación de intenciones junto a las otras cinco: si un cambio masivo `config.set` podría iniciarse ahora en el tenant del llamante, según las condiciones que comprueban el inicio y la reanudación (esta compilación ejecuta `config.set`, la base de datos aplica el protocolo de escritura de atributos de dispositivo y el tenant no tiene filas huérfanas de atributos de dispositivo). Como las demás, responde solo a un token de servicio cuyo sujeto es el servicio de automatización de la plataforma, no escribe nada y se rechaza con `SEAM_TIMEOUT` o `SEAM_BUSY` en lugar de responderse en parte; `ready` es nulo cuando no se pudieron leer los hechos. Es Preview y puede cambiar en una versión menor; en esta versión todavía no la llama nada.

## zh-CN

- **意图批量变更就绪查询（Preview，内部使用）。** device-management 提供 `intentBulkChangeReadiness`，这是其他五个意图观测查询之外的第六个：按照启动和恢复时检查的条件（本构建可执行 `config.set`、数据库强制执行设备属性写入协议、且该租户没有孤立的设备属性行），判断调用方租户当前能否启动一次 `config.set` 批量变更。与其他查询一样，它只响应主体为平台自动化服务的服务令牌，不写入任何内容，并以 `SEAM_TIMEOUT` 或 `SEAM_BUSY` 拒绝，而不会返回部分结果；无法读取这些条件时 `ready` 为 null。它为 Preview，可能在次版本中变更；本版本中尚无任何组件调用它。
