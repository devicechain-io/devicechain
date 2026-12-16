---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Cached reads during the upgrade.** When v1.17 adds columns, v1.16 pods may report `cached plan must not change result type` (SQLSTATE `0A000`) on the first reuse of each affected statement per database connection, and again after a later schema change in the same upgrade. This can affect bulk change headers, lines and runtime state, tenants and tiers, notification state and deferrals, outbound connector lists and publishing, and downlinks awaiting a device acknowledgement in LoRaWAN.
  For this error, retry a read-only request once. The connection discards the stale plan, but a retry can reach another connection. A failed transaction must be rolled back and retried as a whole. If the error recurs, wait for the rollout to finish. Do not resubmit a bulk change or repeat a write based on this error alone. Later scheduled runs retry interrupted bulk change processing, expiry, retention or settlement. A notification that was already delivered can lose its escalation and throttling record, or be delivered again, when the error hits the bookkeeping that follows delivery; finishing the rollout does not restore that record.

## es

- **Consultas en caché durante la actualización.** Cuando v1.17 añade columnas, los pods de v1.16 pueden devolver `cached plan must not change result type` (SQLSTATE `0A000`) la primera vez que cada conexión a la base de datos reutiliza una sentencia afectada, y de nuevo tras otro cambio de esquema dentro de la misma actualización. Puede ocurrir al consultar las cabeceras, las líneas y el estado de ejecución de cambios en bloque, los inquilinos y sus niveles, el estado y los aplazamientos de notificaciones y los envíos descendentes de LoRaWAN a la espera del acuse de recibo del dispositivo, así como al listar o publicar conectores salientes.
  Ante este error, reintenta una sola vez la solicitud de solo lectura. La conexión descarta el plan obsoleto, pero el reintento puede usar otra conexión. Una transacción fallida debe revertirse y reintentarse completa. Si el error se repite, espera a que termine la actualización. No vuelvas a enviar un cambio en bloque ni repitas una escritura solo por este error. Las siguientes ejecuciones programadas retoman el procesamiento, la caducidad, la retención o la liquidación de cambios en bloque que se hayan interrumpido. Una notificación ya enviada puede perder su registro de escalado y de limitación, o enviarse de nuevo, si el error afecta al registro posterior al envío; terminar la actualización no restaura ese registro.

## zh-CN

- **升级期间的缓存查询。** v1.17 添加列后，每个数据库连接首次重用受影响的缓存语句时，v1.16 Pod 都可能报告 `cached plan must not change result type`（SQLSTATE `0A000`）；同一次升级中再有表结构变更时也可能再次出现。受影响的查询包括批量变更的头记录、明细和运行状态，租户和租户层级，通知状态和延迟通知，以及等待设备确认的 LoRaWAN 下行记录，此外还有列出或发布出站连接器时的读取。
  遇到此错误时，只读请求可重试一次。当前连接会丢弃失效的执行计划，但重试可能使用其他连接。失败的事务必须回滚后整体重试。如果再次出现此错误，请等待滚动升级完成。请勿仅因此错误而重新提交批量变更或重复写入。后续的定时执行会重试被中断的批量变更处理、过期处理、数据保留或结果确认任务。如果此错误出现在通知送达之后的记录环节，已送达的通知可能丢失其升级和限流记录，或被再次送达；升级完成后这些记录不会自动恢复。
