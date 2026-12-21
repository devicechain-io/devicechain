---
section: before-upgrade
---

## en

- **Placement changes need READ COMMITTED.** Reassigning a vpartition or setting or clearing a tenant's pin is now refused when the transaction runs at REPEATABLE READ or SERIALIZABLE. The default PostgreSQL isolation is unaffected. If your database or its login sets a stricter `default_transaction_isolation`, reset it to `read committed` before changing placement.

## es

- **Los cambios de ubicación requieren READ COMMITTED.** Reasignar una vpartición, o fijar o quitar la fijación de un inquilino, ahora se rechaza cuando la transacción se ejecuta en REPEATABLE READ o SERIALIZABLE. El aislamiento predeterminado de PostgreSQL no se ve afectado. Si su base de datos o su inicio de sesión establece un `default_transaction_isolation` más estricto, restablézcalo a `read committed` antes de cambiar la ubicación.

## zh-CN

- **放置变更需要 READ COMMITTED。** 当事务以 REPEATABLE READ 或 SERIALIZABLE 运行时，重新分配 vpartition 或设置、清除租户的固定分区现在会被拒绝。PostgreSQL 的默认隔离级别不受影响。如果您的数据库或其登录设置了更严格的 `default_transaction_isolation`，请在更改放置之前将其重置为 `read committed`。
