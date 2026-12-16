---
section: before-upgrade
---

## en

- **`dcctl upgrade` keeps profiling settings.** Unsetting the bootstrap variables no longer removes `pg_stat_statements` from the event store or restarts PostgreSQL for that change. After profiling, explicitly set `TF_VAR_timescale_statement_stats=false`, `TF_VAR_nats_profiling_port=0` and `TF_VAR_nats_profiling_block_rate=0` on upgrade. The broker profiler requires no authentication. Upgrades also preserve broker resource settings, route compression, event store tuning and backup schedules. To change a setting, supply its new value in the environment or the instance's variable files.

## es

- **`dcctl upgrade` conserva la configuración de los perfiles de rendimiento.** Quitar las variables de arranque ya no elimina `pg_stat_statements` del almacén de eventos ni reinicia PostgreSQL por ese cambio. Al terminar las mediciones, establece explícitamente `TF_VAR_timescale_statement_stats=false`, `TF_VAR_nats_profiling_port=0` y `TF_VAR_nats_profiling_block_rate=0` al actualizar. El perfilador del bróker no requiere autenticación. Las actualizaciones también conservan los recursos del bróker, la compresión de rutas, los ajustes del almacén de eventos y los horarios de las copias de seguridad. Para cambiar un ajuste, indica el nuevo valor en el entorno o en los archivos de variables de la instancia.

## zh-CN

- **`dcctl upgrade` 会保留性能分析设置。** 取消设置初始化时使用的环境变量后，升级不会再从事件存储的预加载列表中移除 `pg_stat_statements`，也不会因此重启 PostgreSQL。性能分析结束后，请在升级时显式设置 `TF_VAR_timescale_statement_stats=false`、`TF_VAR_nats_profiling_port=0` 和 `TF_VAR_nats_profiling_block_rate=0`。消息代理的性能分析接口无需身份验证。升级还会保留消息代理的资源设置、路由压缩模式、事件存储参数和备份计划。如需更改设置，请在环境变量或实例的变量文件中指定新值。
