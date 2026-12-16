---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Cached reads during the upgrade.** When v1.17 adds columns, v1.16 pods may report `cached plan must not change result type` (SQLSTATE `0A000`) on the first reuse of each affected statement per database connection. This can affect bulk change headers, lines and runtime state, tenants and tiers, notification state and deferrals, and pending LoRaWAN acknowledgements.
  For this error, retry a read-only request once. The connection discards the stale plan, but a retry can reach another connection. If the error recurs, wait for the rollout to finish. Do not resubmit a bulk change or repeat a write based on this error alone. The next scheduled run retries interrupted bulk change processing, expiry, retention or settlement.

## es

- **Consultas en caché durante la actualización.** Cuando v1.17 añade columnas, los pods de v1.16 pueden devolver `cached plan must not change result type` (SQLSTATE `0A000`) la primera vez que cada conexión a la base de datos reutiliza una sentencia afectada. Puede ocurrir al consultar las cabeceras, las líneas y el estado de ejecución de cambios en bloque, los inquilinos y sus niveles, el estado y los aplazamientos de notificaciones y los acuses de recibo pendientes de LoRaWAN.
  Ante este error, reintenta una sola vez la solicitud de solo lectura. La conexión descarta el plan obsoleto, pero el reintento puede usar otra conexión. Si el error se repite, espera a que termine la actualización. No vuelvas a enviar un cambio en bloque ni repitas una escritura solo por este error. Si se interrumpe el procesamiento, la caducidad, la retención o la liquidación de cambios en bloque, la siguiente ejecución programada retomará el trabajo pendiente.

## zh-CN

- **升级期间的缓存查询。** v1.17 添加列后，每个数据库连接首次重用受影响的缓存语句时，v1.16 Pod 都可能报告 `cached plan must not change result type`（SQLSTATE `0A000`）。受影响的查询包括批量变更的头记录、明细和运行状态，租户和租户层级，通知状态和延迟通知，以及待确认的 LoRaWAN 消息。
  遇到此错误时，只读请求可重试一次。当前连接会丢弃失效的执行计划，但重试可能使用其他连接。如果再次出现此错误，请等待滚动升级完成。请勿仅因此错误而重新提交批量变更或重复写入。如果批量变更处理、过期处理、数据保留或结果确认任务中断，系统会在下一轮定时执行时重试受影响的工作。
