---
section: before-upgrade
---

## en

- **Placement changes need READ COMMITTED.** Reassigning a vpartition or setting or clearing a tenant's pin is now refused when the transaction runs at REPEATABLE READ or SERIALIZABLE. The default PostgreSQL isolation is unaffected. If your database or its login sets a stricter `default_transaction_isolation`, reset it to `read committed` before changing placement. Tenant purges set their own isolation and are not affected, except during the rolling upgrade: a pod of the previous release that completes the purge of a pinned tenant under such a default is refused, and the purge is retried until a pod of this release completes it. A placement change made directly in SQL must lock the `iam_partition_config` row `FOR UPDATE` before it changes an assignment or a pin, and bump its generation in the same transaction, or it may be refused.

## es

- **Los cambios de ubicación requieren READ COMMITTED.** Reasignar una vpartición, o fijar o quitar la fijación de un inquilino, ahora se rechaza cuando la transacción se ejecuta en REPEATABLE READ o SERIALIZABLE. El aislamiento predeterminado de PostgreSQL no se ve afectado. Si su base de datos o su inicio de sesión establece un `default_transaction_isolation` más estricto, restablézcalo a `read committed` antes de cambiar la ubicación. Las purgas de inquilinos fijan su propio aislamiento y no se ven afectadas, salvo durante la actualización progresiva: un pod de la versión anterior que completa la purga de un inquilino fijado con ese valor predeterminado es rechazado, y la purga se reintenta hasta que un pod de esta versión la completa. Un cambio de ubicación hecho directamente en SQL debe bloquear la fila de `iam_partition_config` con `FOR UPDATE` antes de cambiar una asignación o una fijación, e incrementar su generación en la misma transacción; de lo contrario puede ser rechazado.

## zh-CN

- **放置变更需要 READ COMMITTED。** 当事务以 REPEATABLE READ 或 SERIALIZABLE 运行时，重新分配 vpartition 或设置、清除租户的固定分区现在会被拒绝。PostgreSQL 的默认隔离级别不受影响。如果您的数据库或其登录设置了更严格的 `default_transaction_isolation`，请在更改放置之前将其重置为 `read committed`。租户清除会自行设置隔离级别，不受影响；滚动升级期间除外：上一版本的 pod 在这种默认设置下完成已固定租户的清除时会被拒绝，清除会重试，直到本版本的 pod 完成它。直接用 SQL 进行的放置变更必须先以 `FOR UPDATE` 锁定 `iam_partition_config` 行，再更改分配或固定，并在同一事务中递增其 generation，否则可能被拒绝。
