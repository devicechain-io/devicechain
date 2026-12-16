---
section: whats-new
---

## en

- **Bulk changes using snapshots.** The GraphQL schema adds `snapshotToken`, `snapshotKeys` and `snapshotWaves` to the input for `createBulkChange`. In this release you cannot create or run a bulk change from a snapshot. Continue to list device tokens explicitly while `bulkChangeSnapshotCapabilities.startActivated` is false or unavailable.

## es

- **Cambios masivos a partir de instantáneas.** El esquema GraphQL incorpora `snapshotToken`, `snapshotKeys` y `snapshotWaves` a la entrada de `createBulkChange`. En esta versión aún no se pueden crear ni ejecutar cambios masivos a partir de una instantánea. Mientras `bulkChangeSnapshotCapabilities.startActivated` sea falso o no esté disponible, sigue indicando los tokens de los dispositivos de forma explícita.

## zh-CN

- **基于快照的批量变更。** GraphQL 架构为 `createBulkChange` 的输入新增了 `snapshotToken`、`snapshotKeys` 和 `snapshotWaves` 字段。本版本仍无法基于快照创建或执行批量变更。只要 `bulkChangeSnapshotCapabilities.startActivated` 为假或不可用，请继续逐一指定设备令牌。
