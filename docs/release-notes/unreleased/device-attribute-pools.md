---
section: before-upgrade
---

## en

- **Allow time for a rolling restart of device-management.** Existing PostgreSQL connections retain their isolation level after a reset. Check for `read committed` on a new connection before upgrading. On the move from v1.18 to v2.0, `dcctl upgrade` restarts device-management and waits for old pods to exit before running migrations. If the rollout stalls, resolve it and repeat the upgrade. If you run migrations separately, roll all v1.18 device-management replicas after the reset and wait for their old pools to close before migrating.

## es

- **Reserve tiempo para un reinicio gradual de device-management.** Las conexiones existentes de PostgreSQL conservan su nivel de aislamiento tras el cambio. Compruebe que una conexión nueva usa `read committed` antes de actualizar. Al pasar de v1.18 a v2.0, `dcctl upgrade` reinicia device-management y espera a que terminen los pods anteriores antes de ejecutar las migraciones. Si el despliegue se bloquea, solucione el problema y repita la actualización. Si ejecuta las migraciones por separado, reinicie todas las réplicas de device-management v1.18 tras el cambio y espere a que se cierren las conexiones anteriores antes de migrar.

## zh-CN

- **请为 device-management 的滚动重启预留时间。** 重置默认隔离级别后，现有 PostgreSQL 连接仍保留原来的设置。升级前，请确认新连接使用 `read committed`。从 v1.18 升级到 v2.0 时，`dcctl upgrade` 会重启 device-management，等旧 Pod 全部退出后再执行迁移。如果部署停滞，请解决问题后重新升级。如果您单独执行迁移，请在重置后滚动重启所有 v1.18 device-management 副本，等所有旧连接池关闭后再迁移。
