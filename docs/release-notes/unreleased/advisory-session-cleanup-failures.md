---
section: whats-new
order: 708
---

## en

- **Background jobs no longer stall on a leftover database lock.** In v1.18 a failed lock operation could leave a pooled connection holding the lock and delay tenant purges or attribute cleanup. A job now drops the connection when it cannot confirm that it took or released the lock. `devicechain_rdb_advisory_session_cleanup_failures_total{reason}` counts these cases and is expected to be zero. Concurrent device-management jobs also no longer stall each other when only two connections are available.

## es

- **Las tareas en segundo plano ya no se detienen por un bloqueo residual de la base de datos.** En v1.18, una operación de bloqueo fallida podía dejar una conexión del grupo con el bloqueo y retrasar la purga de inquilinos o la limpieza de atributos. Ahora una tarea descarta la conexión si no puede confirmar que obtuvo o liberó el bloqueo. `devicechain_rdb_advisory_session_cleanup_failures_total{reason}` cuenta estos casos y se espera que sea cero. Las tareas simultáneas de device-management tampoco se detienen ya entre sí cuando solo hay dos conexiones disponibles.

## zh-CN

- **后台任务不再因遗留的数据库锁而停滞。** 在 v1.18 中，锁操作失败后，连接池中的连接可能仍持有锁，从而延迟租户清除或属性清理。现在，任务在无法确认锁是否已获取或已释放时会丢弃该连接。`devicechain_rdb_advisory_session_cleanup_failures_total{reason}` 统计这些情况，预期为零。即使只有两个可用连接，device-management 的并发任务也不再相互阻塞。
