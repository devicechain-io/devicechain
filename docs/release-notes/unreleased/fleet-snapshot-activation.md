---
section: whats-new
---

## en

- **Bulk changes using snapshots.** The GraphQL schema adds `snapshotToken`, `snapshotKeys` and `snapshotWaves` to the input for `createBulkChange`. Snapshot discovery through `bulkChangeSnapshotCapabilities` remains in Preview. The review contract now allows up to 16 configuration keys. During a rolling upgrade, v1.16 pods report `contractVersion: 1` and `maxKeys: 1`, while v1.17 pods report `contractVersion: 2` and `maxKeys: 16`. While both versions are present, expect `maxTargets: 256` and `startActivated: false`. You can still list device tokens explicitly. Since v1.16, `createFleetTargetSnapshot` can capture up to 100,000 devices without a flag. The v1.17 opt-in controls building and running a bulk change from that snapshot.

## es

- **Cambios masivos a partir de instantáneas.** El esquema GraphQL incorpora `snapshotToken`, `snapshotKeys` y `snapshotWaves` a la entrada de `createBulkChange`. La consulta de capacidades de instantáneas mediante `bulkChangeSnapshotCapabilities` sigue en vista previa (Preview). El contrato de revisión ahora admite hasta 16 claves de configuración. Durante una actualización gradual, los pods de v1.16 devuelven `contractVersion: 1` y `maxKeys: 1`, mientras que los de v1.17 devuelven `contractVersion: 2` y `maxKeys: 16`. Mientras convivan ambas versiones, se esperan `maxTargets: 256` y `startActivated: false`. Puedes seguir indicando los tokens de los dispositivos de forma explícita. Desde v1.16, `createFleetTargetSnapshot` permite capturar hasta 100.000 dispositivos sin activar ninguna opción. La opción de v1.17 controla la creación y la ejecución de cambios masivos a partir de esa instantánea.

## zh-CN

- **基于快照的批量变更。** GraphQL 架构为 `createBulkChange` 的输入新增了 `snapshotToken`、`snapshotKeys` 和 `snapshotWaves` 字段。通过 `bulkChangeSnapshotCapabilities` 查询快照能力的功能仍处于预览阶段（Preview）。新版审核协议最多支持 16 个配置键。滚动升级期间，v1.16 Pod 返回 `contractVersion: 1` 和 `maxKeys: 1`，v1.17 Pod 返回 `contractVersion: 2` 和 `maxKeys: 16`。两个版本共存时，预计返回 `maxTargets: 256` 和 `startActivated: false`。你仍可显式列出设备令牌。从 v1.16 起，无需启用任何开关即可通过 `createFleetTargetSnapshot` 创建最多包含 100,000 台设备的目标快照。v1.17 的预览开关控制能否基于该快照创建和执行批量变更。
