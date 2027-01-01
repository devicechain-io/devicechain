---
section: before-upgrade
---

## en

- **Buildings can run alone.** Buildings and snapshot bulk changes are two Previews, and both are off by default. After upgrading all device-management pods, you can enable `buildingsPreview.enabled` on its own. Either Preview grants device-management permission to list pods in the instance namespace. If you already enabled both, keep both settings to retain snapshot bulk changes. Drain or abort active snapshot changes before turning off `fleetSnapshotScalePreview.enabled`.

## es

- **Los edificios se pueden activar por separado.** Los edificios y los cambios masivos por instantánea son dos vistas previas, ambas desactivadas por defecto. Tras actualizar todos los pods de device-management, puedes activar solo `buildingsPreview.enabled`. Cualquiera de las dos vistas previas da a device-management permiso para listar los pods del espacio de nombres de la instancia. Si ya activaste ambas, conserva los dos ajustes para seguir usando los cambios masivos por instantánea. Espera a que terminen los cambios por instantánea en curso o cancélalos antes de desactivar `fleetSnapshotScalePreview.enabled`.

## zh-CN

- **建筑功能可单独启用。** 建筑和基于快照的批量变更是两项预览功能，默认都关闭。升级所有 device-management Pod 后，可以单独启用 `buildingsPreview.enabled`。启用任一预览功能都会授予 device-management 列出实例命名空间中 Pod 的权限。如果已经启用两项功能，请保留这两项设置以继续使用基于快照的批量变更。关闭 `fleetSnapshotScalePreview.enabled` 前，请等待正在进行的快照批量变更完成或将其取消。
