---
section: before-upgrade
---

## en

- **Protect fleet adoption keys before old and new pods serve together.** Set `log_parameter_max_length = 0` and `log_parameter_max_length_on_error = 0` for the fleet runtime login. Disable plan logging (`auto_explain.log_min_duration = -1` when loaded), parameter auditing and SQL-logging proxies for both provider and dcctl connections. Verify the effective settings with `SHOW` in existing serving sessions, including v1.18 pools. Role defaults apply at login. If verification is impossible, pause adoption, drain and reconnect those pools and verify the new sessions before upgrading. Keep these controls in place. New pods check core statement logging and `auto_explain` and suppress error parameters for the adoption transaction. Older pods lack these checks.

## es

- **Protege las claves de adopción de Fleet antes de que convivan los pods de ambas versiones.** Configura `log_parameter_max_length = 0` y `log_parameter_max_length_on_error = 0` para el usuario de ejecución de Fleet. Desactiva el registro de planes (`auto_explain.log_min_duration = -1` si está cargado), la auditoría de parámetros y los proxies que registran SQL en las conexiones del proveedor y de dcctl. Verifica con `SHOW` los valores efectivos en las sesiones existentes, incluidos los grupos de conexiones de v1.18. Los valores del rol se aplican al iniciar sesión. Si no puedes comprobarlos, pausa la adopción, vacía los grupos, reconecta y verifica las sesiones nuevas antes de actualizar. Mantén estas medidas. Los pods nuevos comprueban el registro de sentencias de PostgreSQL y `auto_explain` y suprimen los parámetros en caso de error en la transacción de adopción. Los anteriores carecen de estas protecciones.

## zh-CN

- **在新旧 Pod 同时提供服务前保护 Fleet 接管密钥。** 为 Fleet 运行时登录角色设置 `log_parameter_max_length = 0` 和 `log_parameter_max_length_on_error = 0`。对提供方和 dcctl 的连接禁用执行计划日志（如已加载，请设置 `auto_explain.log_min_duration = -1`）和参数审计，并避开记录 SQL 的代理。请在现有服务会话（包括 v1.18 连接池）中用 `SHOW` 验证实际值。角色默认值仅在登录时生效。若无法验证，请暂停接管，排空连接池，重新连接并验证新会话，再开始升级。请持续保留这些措施。新 Pod 会检查 PostgreSQL 内置语句日志和 `auto_explain`，并在接管事务出错时禁止记录参数。旧 Pod 没有这些保护。
