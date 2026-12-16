---
section: whats-new
---

## en

- **Bulk change at fleet scale (preview).** A new chart value, `fleetSnapshotScalePreview.enabled` (default `false`), lets an install opt in to snapshot-based bulk changes of up to 100,000 devices. When it is on, device-management gets read-only permission to list the pods in its namespace, and it starts snapshot changes only after every device-management replica has run the same image, with the value set, for 30 seconds. Until then that replica posts no bulk change at all, explicit device lists included. Until then, and on every install that leaves the value off (where snapshot execution stays disabled, as before), `bulkChangeSnapshotCapabilities.startActivated` stays false and explicit device lists keep their usual limit. Set it with `dcctl upgrade --values` on a test install. The tenant's tier must also allow fleet operations of that size. Measured on test clusters, a single bulk change posts about 130 lines per second, so posting to 100,000 devices takes about 13 minutes; higher posting throughput is planned.

## es

- **Cambios masivos a escala de flota (vista previa).** Un nuevo valor del chart, `fleetSnapshotScalePreview.enabled` (por defecto `false`), permite que una instalación active los cambios masivos basados en instantáneas de hasta 100.000 dispositivos. Cuando está activado, device-management recibe permiso de solo lectura para listar los pods de su espacio de nombres y solo inicia cambios con instantáneas cuando todas sus réplicas llevan 30 segundos ejecutando la misma imagen con el valor activado. Hasta entonces, esa réplica no publica ningún cambio masivo, tampoco los de listas explícitas de dispositivos. Hasta entonces, y en toda instalación que deje el valor desactivado (donde la ejecución con instantáneas sigue desactivada, como antes), `bulkChangeSnapshotCapabilities.startActivated` sigue siendo falso y las listas explícitas de dispositivos mantienen su límite habitual. Actívelo con `dcctl upgrade --values` en una instalación de pruebas. El nivel del inquilino también debe permitir operaciones de flota de ese tamaño. En clústeres de prueba, un único cambio masivo publica unas 130 líneas por segundo, por lo que publicar en 100.000 dispositivos lleva unos 13 minutos; está previsto aumentar este rendimiento.

## zh-CN

- **舰队规模的批量更改（预览）。** 新的 chart 值 `fleetSnapshotScalePreview.enabled`（默认 `false`）允许安装选择启用基于快照、最多 100,000 台设备的批量更改。启用后，device-management 获得列出其命名空间内 pod 的只读权限，并且只有在所有 device-management 副本以启用该值的方式运行同一镜像满 30 秒后才会开始快照更改。在此之前，该副本不会发布任何批量更改，包括显式设备列表的更改。在此之前，以及在所有未启用该值的安装中（这些安装中基于快照的执行仍像以前一样处于禁用状态），`bulkChangeSnapshotCapabilities.startActivated` 保持为假，显式设备列表仍沿用原有上限。请在测试安装上通过 `dcctl upgrade --values` 设置该值。租户的套餐等级也必须允许该规模的舰队操作。在测试集群上实测，单个批量更改每秒约发布 130 行，因此向 100,000 台设备发布约需 13 分钟；更高的发布吞吐量已在计划中。
