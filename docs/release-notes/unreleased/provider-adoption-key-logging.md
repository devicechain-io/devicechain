---
section: before-upgrade
---

## en

- **Fleet provider: adoption keys are never sent to a logging session.** The provider now suppresses bind parameters on error for the transaction that sends a project's adoption key, and refuses to plan or accept an adoption while PostgreSQL logs successful statements of the fleet runtime login with their parameters (`log_statement`, duration logging or sampling, with `log_parameter_max_length` other than `0`). If your fleet database logs statements, set `log_parameter_max_length = 0` for that login before upgrading. Keep it out of parameter auditing and SQL-logging proxies too.

## es

- **Proveedor de Fleet: las claves de adopción nunca se envían a una sesión que registra.** El proveedor suprime ahora los parámetros enlazados en caso de error en la transacción que envía la clave de adopción de un proyecto, y se niega a planificar o aceptar una adopción mientras PostgreSQL registre con sus parámetros las sentencias correctas del usuario de ejecución de Fleet (`log_statement`, el registro o el muestreo por duración, con `log_parameter_max_length` distinto de `0`). Si tu base de datos de Fleet registra sentencias, configura `log_parameter_max_length = 0` para ese usuario antes de actualizar. Mantenlo además fuera de la auditoría de parámetros y de los proxies que registran SQL.

## zh-CN

- **Fleet 提供方：接管密钥绝不会发送到记录日志的会话。** 提供方现在会在发送项目接管密钥的事务中禁止在出错时记录绑定参数；当 PostgreSQL 会连同参数记录 Fleet 运行时登录角色的成功语句时（`log_statement`、按耗时记录或采样，且 `log_parameter_max_length` 不为 `0`），提供方会拒绝规划或接受接管。如果 Fleet 数据库会记录语句，请在升级前为该登录角色设置 `log_parameter_max_length = 0`。同时请让它不受参数审计，也不经过记录 SQL 的代理。
