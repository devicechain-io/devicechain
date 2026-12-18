---
section: before-upgrade
---

## en

- **Device reads during the upgrade.** The device-management migration adds columns to the devices table. A device-management pod from the previous release can report `cached plan must not change result type` (SQLSTATE `0A000`) the first time each database connection reuses a device read prepared before the migration. Retry the request or send it to an upgraded replica.

## es

- **Lecturas de dispositivos durante la actualización.** La migración de device-management añade columnas a la tabla de dispositivos. Un pod de device-management de la versión anterior puede notificar `cached plan must not change result type` (SQLSTATE `0A000`) la primera vez que cada conexión a la base de datos reutiliza una lectura de dispositivos preparada antes de la migración. Reintente la solicitud o envíela a una réplica actualizada.

## zh-CN

- **升级期间的设备读取。** device-management 迁移会向设备表添加列。对于迁移前已预处理的设备读取语句，上一版本的 device-management Pod 在每个数据库连接首次重用该语句时，可能会报告 `cached plan must not change result type`（SQLSTATE `0A000`）。请重试请求，或将其发送到已升级的副本。
