---
section: before-upgrade
order: 40
---

## en

- **Use `read committed` for PostgreSQL device attribute writes.** The database refuses changes to a device's `SHARED` attributes at any other isolation level, including in pre-existing sessions during the rollout.
  - In the instance namespace, the Kubernetes identity running `dcctl upgrade` needs `get` on the `device-management` Deployment and `list` on `pods`. If the Deployment is configured to run replicas, the identity also needs `patch` on that Deployment for the pre-migration restart.
  - Before the upgrade, run `SHOW default_transaction_isolation;` in the instance database with the device-management login. Reset any server, database or login override to `read committed` and ensure existing sessions writing these attributes also use it. Before moving from v1.18 to v2.0, `dcctl upgrade` checks each writer login, including role members. If it refuses, follow the instructions it prints. Restart any external connection pooler such as PgBouncer so that its server connections pick up the new setting, then rerun the command. Allow up to 15 minutes for device-management to restart and close old connections. The command refuses, before changing anything, a paused device-management Deployment or a strategy that could stop every replica at once. Each retry restarts device-management again. For manual migrations, restart all v1.18 replicas after a reset and wait for old pods to exit before migrating. Keep the setting at `read committed` after the upgrade. Default PostgreSQL installations need no change.

## es

- **Usa `read committed` para escribir atributos de dispositivo en PostgreSQL.** La base de datos rechaza cambios en los atributos `SHARED` de un dispositivo con cualquier otro nivel de aislamiento, incluso en sesiones abiertas antes del despliegue.
  - En el espacio de nombres de la instancia, la identidad de Kubernetes que ejecuta `dcctl upgrade` necesita el permiso `get` sobre el Deployment de `device-management` y `list` sobre `pods`. Si el Deployment está configurado para ejecutar réplicas, también necesita `patch` sobre ese Deployment para reiniciarlo antes de la migración.
  - Antes de actualizar, ejecuta `SHOW default_transaction_isolation;` en la base de datos de la instancia con la cuenta de device-management. Restablece a `read committed` los ajustes del servidor, de la base de datos o de la cuenta que cambien el valor predeterminado y comprueba que las sesiones abiertas que escriben estos atributos también usen ese nivel. Antes de pasar de v1.18 a v2.0, `dcctl upgrade` comprueba cada cuenta con permisos de escritura, incluidos los que se obtienen por pertenecer a un rol. Si la comprobación falla, sigue las instrucciones que muestra. Reinicia cualquier gestor externo de conexiones, como PgBouncer, para que sus conexiones al servidor usen el nuevo valor y repite el comando. Reserva hasta 15 minutos para que device-management se reinicie y cierre las conexiones anteriores. Antes de cambiar nada, el comando rechaza un Deployment de device-management en pausa o una estrategia que pueda detener todas las réplicas a la vez. Cada reintento vuelve a reiniciar device-management. Si migras manualmente, reinicia todas las réplicas de v1.18 tras el cambio y espera a que terminen los pods anteriores antes de migrar. Mantén el valor en `read committed` después de actualizar. Las instalaciones de PostgreSQL con los valores predeterminados no requieren cambios.

## zh-CN

- **写入设备属性时使用 PostgreSQL 的 `read committed` 隔离级别。** 数据库会拒绝在其他隔离级别下修改设备的 `SHARED` 属性，包括滚动部署期间已打开的会话。
  - 在实例命名空间中，运行 `dcctl upgrade` 的 Kubernetes 身份需要对 `device-management` Deployment 具有 `get` 权限，并对 `pods` 具有 `list` 权限。如果该 Deployment 配置为运行副本，还需要对它具有 `patch` 权限，以便在迁移前重启。
  - 升级前，请使用 device-management 的登录账号在实例数据库中执行 `SHOW default_transaction_isolation;`。将服务器、数据库或登录账号中覆盖默认值的设置重置为 `read committed`，并确保写入这些属性的现有会话也使用该级别。从 v1.18 升级到 v2.0 前，`dcctl upgrade` 会检查具有写入权限的每个登录账号，包括通过角色成员资格获得权限的账号。如果检查失败，请按照提示操作。重启 PgBouncer 等外部连接池，让其服务器连接使用新设置，然后重新执行命令。请为 device-management 重启和关闭旧连接预留最多 15 分钟。如果 device-management 的 Deployment 已暂停，或其更新策略可能同时停止所有副本，该命令会在进行任何更改之前拒绝执行。每次重试都会再次重启 device-management。如果手动迁移，请在重置后重启所有 v1.18 副本，并等旧 Pod 全部退出后再迁移。升级后仍请保持 `read committed`。使用默认设置的 PostgreSQL 安装无需更改。
