---
section: before-upgrade
---

## en

- **Database migrations.** If a service runs migrations at startup and its database pool has `maxOpenConnections` set to `1`, raise it to at least `2` or use `0` for the default before upgrading. Startup now reports a configuration error instead of hanging. The migration lock needs one connection and the migration statements need another.

## es

- **Migraciones de bases de datos.** Si un servicio ejecuta migraciones al arrancar y su grupo de conexiones tiene `maxOpenConnections` en `1`, aumenta el valor a `2` como mínimo o usa `0` para aplicar el valor predeterminado antes de actualizar. Ahora el servicio indica un error de configuración en lugar de quedarse bloqueado al arrancar. El bloqueo de migración necesita una conexión y las sentencias de migración necesitan otra.

## zh-CN

- **数据库迁移。** 如果服务在启动时执行迁移，且数据库连接池的 `maxOpenConnections` 设为 `1`，请在升级前将其调至至少 `2`，或设为 `0` 以使用默认值。现在，服务会在启动时报告配置错误，不再无限等待。迁移锁需要占用一个连接，执行迁移语句还需要另一个连接。
