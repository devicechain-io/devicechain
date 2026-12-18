---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Recover a stalled Helm upgrade forward at any version.** Leave `--atomic` off. If a release is left pending, follow **A Helm release left pending is recovered forward, never rolled back** in the [v1.17 upgrade instructions](#v1170-before-upgrade). This procedure supersedes the rollback advice in the v1.16 notes.
- **Explicit-list bulk changes since v1.17.** When creating a `config.set` change, pass an exactly representable `LONG` value. A new request that previously rounded the value now returns `INVALID_REQUEST`. Bulk changes created before the upgrade still replay as recorded. When `fleetSnapshotScalePreview.enabled` is set, an opted-in replica pauses all bulk-change posting, including explicit lists, until its pod census allows snapshot starts. Check `bulkChangeSnapshotCapabilities.startActivated` after enabling the Preview.

## es

- **Recupera hacia delante cualquier actualización de Helm atascada.** Deja `--atomic` desactivado. Si una release queda pendiente, sigue el procedimiento de recuperación de releases pendientes en las [instrucciones de actualización a v1.17](#v1170-before-upgrade). Este procedimiento sustituye la recomendación de revertir la release que figura en las notas de v1.16.
- **Cambios masivos con listas explícitas desde v1.17.** Al crear un cambio `config.set`, pasa un valor `LONG` que pueda representarse con exactitud. Una solicitud nueva que antes redondeaba el valor ahora devuelve `INVALID_REQUEST`. Los cambios masivos creados antes de la actualización se siguen reproduciendo tal como se registraron. Si activas `fleetSnapshotScalePreview.enabled`, cada réplica con la vista previa activada pausa la aplicación de todos los cambios masivos, incluidos los de listas explícitas, hasta que su comprobación de pods permita iniciar cambios por instantánea. Comprueba `bulkChangeSnapshotCapabilities.startActivated` después de activar la vista previa.

## zh-CN

- **任何版本的 Helm 升级卡住时都应向前恢复。** 请关闭 `--atomic`。如果 release 一直处于待处理状态，请按 [v1.17 升级说明](#v1170-before-upgrade)中待处理 Helm release 的恢复流程操作。此流程取代 v1.16 说明中的回滚建议。
- **自 v1.17 起，使用显式设备列表的批量变更。** 创建 `config.set` 变更时，请传入可精确表示的 `LONG` 值。过去会对该值进行舍入的新请求现在会返回 `INVALID_REQUEST`。升级前创建的批量变更仍按原记录重放。设置 `fleetSnapshotScalePreview.enabled` 后，启用预览的副本会暂停执行所有批量变更，包括显式设备列表的变更，直到其 Pod 检查允许启动快照变更。启用预览后，请检查 `bulkChangeSnapshotCapabilities.startActivated`。
