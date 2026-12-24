---
section: whats-new
---

## en

- In v1.18, operators could see **tenant purges or orphaned device attribute cleanup delayed** in the rare case that a PostgreSQL lock operation failed and a pooled connection kept the lock. Background jobs now discard the connection if they cannot confirm acquisition or release, so other workers can take the lock when the session ends.

## es

- En la versión 1.18, los operadores podían observar **retrasos en la purga de inquilinos o en la limpieza de atributos huérfanos de dispositivos** si, en raras ocasiones, fallaba una operación de bloqueo de PostgreSQL y una conexión del grupo conservaba el bloqueo. Ahora las tareas en segundo plano descartan la conexión si no pueden confirmar la adquisición o la liberación del bloqueo, de modo que otros procesos puedan adquirirlo al terminar la sesión.

## zh-CN

- 在 v1.18 中，极少数情况下，PostgreSQL 锁操作失败后，连接池中的连接仍持有锁，运维人员可能会发现**租户清除或设备孤立属性清理出现延迟**。现在，后台任务在无法确认锁是否已获取或已释放时会丢弃该连接，其他工作进程可在该会话结束后获取锁。
