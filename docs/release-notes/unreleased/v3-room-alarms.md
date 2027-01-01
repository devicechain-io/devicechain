---
section: whats-new
---

## en

- **Alarms for a room (Preview).** A detection rule can raise an alarm when a device enters or leaves a room of a published building plan. In the building's editor, choose **Use in rules** beside a room; it gets a geofence that follows the plan, and a plan that changes such a room is published only after a person has confirmed the new shape. Off by default: an operator turns on `buildingsPreview.roomFences`, which also needs `buildingsPreview.v3Writes` and `zones3dPreview.enabled`, in an upgrade of its own after every pod runs this release. See [Alarms for a room](../user-guide/buildings.md#room-alarms).

## es

- **Alarmas para una sala (vista previa).** Una regla de detección puede generar una alarma cuando un dispositivo entra en una sala de un plano de edificio publicado o sale de ella. En el editor del edificio, elige **Usar en reglas** junto a una sala; la sala recibe una geocerca que sigue al plano, y un plano que cambia una sala así solo se publica cuando una persona ha confirmado la nueva forma. Está desactivado por defecto: un operador activa `buildingsPreview.roomFences`, que también necesita `buildingsPreview.v3Writes` y `zones3dPreview.enabled`, en una actualización independiente cuando todos los pods ejecuten esta versión. Consulta [Alarmas para una sala](../user-guide/buildings.md#room-alarms).

## zh-CN

- **房间告警（预览）。** 检测规则可以在设备进入或离开已发布建筑平面图中的房间时触发告警。在建筑的编辑器中，选择房间旁的**用于规则**，该房间就会获得一个随平面图而变的地理围栏；更改此类房间的平面图只有在有人确认新形状之后才会发布。此功能默认关闭：在所有 Pod 都运行此版本后，由运维人员通过一次独立升级启用 `buildingsPreview.roomFences`，它还需要 `buildingsPreview.v3Writes` 和 `zones3dPreview.enabled`。参见[房间告警](../user-guide/buildings.md#room-alarms)。
