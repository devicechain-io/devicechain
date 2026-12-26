---
section: whats-new
---

## en

- **Gate crossings and lap times (Preview).** A new detection rule type finds when a device passes through a gate, a box geofence, between two positions, and in which direction. Passages are recorded for 90 days: a gate's **Crossings** tab and the new `gateCrossings` query list them with their times and speed. It needs the `areas3dPreview.enabled` setting, and the times are for demonstration, not certified timing. See [Gate crossings](../concepts/geofencing.md#gate-crossings).
- **Rule health follows `location:read`.** When and how often a rule that reads positions fired is now shown only to a caller that also holds `location:read`, as its alarms and live detections already are. Everyone else sees the rule and its status.

## es

- **Pasos por una puerta y tiempos de vuelta (vista previa).** Un nuevo tipo de regla de detección encuentra cuándo un dispositivo atraviesa una puerta, una geocerca de tipo caja, entre dos posiciones, y en qué sentido. Los pasos se registran durante 90 días: la pestaña **Pasos** de una puerta y la nueva consulta `gateCrossings` los muestran con su hora y velocidad. Requiere el ajuste `areas3dPreview.enabled`, y los tiempos son para demostración, no un cronometraje certificado. Consulta [Pasos por una puerta](../concepts/geofencing.md#gate-crossings).
- **La salud de las reglas respeta `location:read`.** Cuándo y cuántas veces se disparó una regla que lee posiciones solo se muestra ahora a quien además tiene `location:read`, igual que sus alarmas y detecciones en vivo. Los demás ven la regla y su estado.

## zh-CN

- **穿越门与单圈时间（预览）。** 新的检测规则类型可以找出设备何时在两个位置之间穿过一道门（即长方体围栏），以及穿越的方向。穿越记录保留 90 天：门的**穿越记录**选项卡和新的 `gateCrossings` 查询会列出其时间和速度。此功能需要 `areas3dPreview.enabled` 设置，时间仅供演示，不是经认证的计时。请参阅[穿越门](../concepts/geofencing.md#gate-crossings)。
- **规则健康状态遵循 `location:read`。** 对于读取位置的规则，其触发时间和次数现在只对同时拥有 `location:read` 的调用方显示，与其告警和实时检测一致。其他人只能看到规则及其状态。
