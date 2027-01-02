---
section: before-upgrade
order: 2
---

## en

- **[Building plans](../user-guide/buildings.md#enable).** Set up the instance object store for floor pictures. In a separate upgrade, turn on `fleetSnapshotScalePreview.enabled` and `buildingsPreview.enabled` together. Wait for all device-management pods to be replaced.
- Use v2.2 `dcctl` for restores. After `buildingsPreview.v2Writes` for multiple floors, enable `buildingsPreview.v3Writes` for equipment. Apply each switch in its own upgrade. Enable `zones3dPreview.enabled` for 3D zones, then `buildingsPreview.roomFences` for room alarms.
- **[Back up floor pictures separately](./disaster-recovery.md#object-store-backup).** Pause building edits before the database backup. Back up the object store next. Resume edits when the copy finishes.
- Disable `roomFences` before or when you disable `v3Writes` or 3D zones. Existing room alarms still work. Turning off `v3Writes` keeps published plans with equipment visible but blocks saving or publishing such plans. Turning off `buildingsPreview.enabled` hides plans without deleting them. To stop a room alarm, remove the geofence from the rule and publish the profile.

## es

- **[Planos de edificios](../user-guide/buildings.md#enable).** Prepara el almacén de objetos de la instancia para las imágenes de las plantas. En una actualización aparte, activa a la vez `fleetSnapshotScalePreview.enabled` y `buildingsPreview.enabled`. Espera a que se sustituyan todos los pods de device-management.
- Usa el `dcctl` de v2.2 para las restauraciones. Tras activar `buildingsPreview.v2Writes` para varias plantas, activa `buildingsPreview.v3Writes` para los equipos. Haz cada paso en una actualización aparte. Activa `zones3dPreview.enabled` para las zonas 3D y después `buildingsPreview.roomFences` para las alarmas de sala.
- **[Haz una copia aparte de las imágenes de las plantas](./disaster-recovery.md#object-store-backup).** Pausa la edición de edificios antes de copiar la base de datos. Después copia el almacén de objetos. Reanuda la edición cuando termine la copia.
- Desactiva `roomFences` antes de desactivar `v3Writes` o las zonas 3D, o a la vez. Las alarmas de sala existentes siguen funcionando. Si desactivas `v3Writes`, aún puedes ver los planos publicados con equipos, pero no puedes guardar ni publicar planos con equipos. Si desactivas `buildingsPreview.enabled`, los planos se ocultan sin borrarse. Para detener una alarma de sala, quita la geocerca de la regla y publica el perfil.

## zh-CN

- **[建筑平面图](../user-guide/buildings.md#enable)。** 先为楼层图片准备好实例的对象存储。单独升级一次，同时启用 `fleetSnapshotScalePreview.enabled` 和 `buildingsPreview.enabled`。等所有 device-management Pod 都完成替换。
- 请用 v2.2 的 `dcctl` 恢复备份。先启用 `buildingsPreview.v2Writes` 支持多楼层，再启用 `buildingsPreview.v3Writes` 以保存带设备的平面图。每一步都要单独升级。先启用三维区域 `zones3dPreview.enabled`，再启用房间围栏 `buildingsPreview.roomFences`。
- **[单独备份楼层图片](./disaster-recovery.md#object-store-backup)。** 在备份数据库之前暂停编辑建筑。随后备份对象存储。等复制完成后再恢复编辑。
- 关闭 `v3Writes` 或三维区域之前或同时，请关闭 `roomFences`。已有的房间告警仍会触发。关闭 `v3Writes` 后，仍可查看已发布的带设备平面图，但无法保存或发布带设备的平面图。关闭 `buildingsPreview.enabled` 会隐藏所有平面图，数据仍保留。要停止房间告警，请从规则中移除地理围栏并发布配置文件。
