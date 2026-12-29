---
section: whats-new
order: 100
---

## en

- **Geofences with a height range (Preview).** A fence can carry a lowest and a highest height above the WGS84 ellipsoid, and `geo.inFence` checks both. A position that reports no height is skipped and counted, never treated as outside. Saving one is off by default: after every pod runs this release, set `areas3dPreview.enabled` to `true` in an upgrade of its own. See [Fences with a height range](../concepts/geofencing.md#height-range).

## es

- **Geocercas con un rango de altura (vista previa).** Una geocerca puede llevar una altura mínima y una máxima sobre el elipsoide WGS84, y `geo.inFence` comprueba ambas. Una posición que no informa su altura se omite y se cuenta; nunca se trata como si estuviera fuera. Guardarlas está desactivado de forma predeterminada: cuando todos los pods ejecuten esta versión, establece `areas3dPreview.enabled` en `true` en una actualización propia. Consulta [Geocercas con un rango de altura](../concepts/geofencing.md#height-range).

## zh-CN

- **带高度范围的围栏（预览）。** 围栏可以带有 WGS84 椭球面以上的最低高度和最高高度，`geo.inFence` 会同时检查两者。未报告高度的位置会被跳过并计数，绝不会被视为在围栏外。默认不允许保存此类围栏：待所有 Pod 都运行本版本后，在一次单独的升级中将 `areas3dPreview.enabled` 设为 `true`。请参阅[带高度范围的围栏](../concepts/geofencing.md#height-range)。
