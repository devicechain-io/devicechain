---
section: before-upgrade
---

## en

- **Protect fleet adoption keys before old and new pods serve together.** Set `log_parameter_max_length = 0` and `log_parameter_max_length_on_error = 0` for the fleet runtime login. Set `debug_print_parse`, `debug_print_rewritten` and `debug_print_plan` to `off`. Set `auto_explain.log_min_duration = -1` when loaded. Disable parameter auditing and exclude provider and dcctl connections from SQL-logging proxies. Verify the effective settings with `SHOW` in existing serving sessions, including v1.18 pools. Role defaults apply at login. If verification is impossible, pause adoption, drain and reconnect those pools and verify the new sessions before upgrading. Keep these controls in place. New pods and dcctl disable and verify the three built-in debug settings within the adoption transaction before binding the key. They also check parameter logging and `auto_explain`. Older pods lack these checks.

## es

- **Protege las claves de adopción de Fleet antes de que convivan los pods de ambas versiones.** Configura `log_parameter_max_length = 0` y `log_parameter_max_length_on_error = 0` para el usuario de ejecución de Fleet. Configura `debug_print_parse`, `debug_print_rewritten` y `debug_print_plan` en `off`, y `auto_explain.log_min_duration = -1` si el módulo está cargado. Desactiva la auditoría de parámetros y excluye las conexiones del proveedor y de dcctl de los proxies que registran SQL. Verifica con `SHOW` los valores efectivos en las sesiones existentes, incluidos los grupos de conexiones de v1.18. Los valores del rol se aplican al iniciar sesión. Si no puedes comprobarlos, pausa la adopción, vacía los grupos, reconecta y verifica las sesiones nuevas antes de actualizar. Mantén estas medidas. Los pods nuevos y dcctl desactivan y verifican los tres ajustes de depuración dentro de la transacción de adopción antes de vincular la clave. También comprueban el registro de parámetros y `auto_explain`. Los anteriores carecen de estas protecciones.

## zh-CN

- **在新旧 Pod 同时提供服务前保护 Fleet 接管密钥。** 为 Fleet 运行时登录角色设置 `log_parameter_max_length = 0` 和 `log_parameter_max_length_on_error = 0`。将 `debug_print_parse`、`debug_print_rewritten` 和 `debug_print_plan` 设为 `off`。如果已加载 auto_explain 模块，请设置 `auto_explain.log_min_duration = -1`。对提供方和 dcctl 的连接禁用参数审计，并避开记录 SQL 的代理。请在现有服务会话（包括 v1.18 连接池）中用 `SHOW` 验证实际值。角色默认值仅在登录时生效。若无法验证，请暂停接管，排空连接池，重新连接并验证新会话，再开始升级。请持续保留这些措施。新 Pod 和 dcctl 会在接管事务内禁用并验证这三项内置调试设置，然后才绑定密钥。它们还会检查参数日志和 `auto_explain`。旧 Pod 没有这些保护。
