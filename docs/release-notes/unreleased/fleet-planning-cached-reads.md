---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Bulk change reads during the upgrade.** After the fleet planning migration, a v1.16 device-management pod may report `cached plan must not change result type` (SQLSTATE `0A000`) once per cached statement on each database connection. Retry the read. It wrote nothing, so do not resubmit the bulk change. If processing, expiry, retention or settlement stops partway through a scheduled run, the next run retries the affected work.

## es

- **Consultas de cambios en bloque durante la actualización.** Tras la migración de la planificación de la flota, un pod de device-management de v1.16 puede devolver `cached plan must not change result type` (SQLSTATE `0A000`) una vez por cada sentencia en caché en cada conexión a la base de datos. Repite la consulta. No modificó ningún dato, así que no vuelvas a enviar el cambio en bloque. Si se interrumpe una tarea programada de procesamiento, caducidad, retención o liquidación, la siguiente ejecución retomará el trabajo pendiente.

## zh-CN

- **升级期间查询批量变更。** 完成设备群规划相关的数据库迁移后，v1.16 的 device-management Pod 可能会报告 `cached plan must not change result type`（SQLSTATE `0A000`）。每个数据库连接上的每条缓存语句都可能触发一次此错误。请重试查询。查询未写入任何数据，无需重新提交批量变更。如果定期执行的变更处理、过期处理、数据保留或结果确认任务中断，系统会在下一轮重试受影响的工作。
