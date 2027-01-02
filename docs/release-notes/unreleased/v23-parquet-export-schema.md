---
section: before-upgrade
---

## en

- **Measurement storage.** Event management adds a nullable batch identifier and two tenant tables for the Parquet Preview. Existing writers can keep inserting readings. The upgrade briefly needs an exclusive lock on the measurement table. Export defaults to off. Leave the new setting out of shared configuration while older pods are running.

## es

- **Almacenamiento de mediciones.** La gestión de eventos añade un identificador de lote opcional y dos tablas por inquilino para la versión preliminar de Parquet. Los procesos actuales pueden seguir insertando lecturas. La actualización requiere un breve bloqueo exclusivo de la tabla de mediciones. La exportación está desactivada por defecto. Omita el nuevo ajuste en la configuración compartida mientras haya pods de versiones anteriores.

## zh-CN

- **测量数据存储。** 事件管理服务为 Parquet 预览版新增可为空的批次标识和两张按租户隔离的表。现有写入程序可以继续插入读数。升级时需要短暂独占锁定测量表。导出功能默认关闭。旧版 Pod 仍在运行时，请勿在共享配置中加入新设置。
