---
section: whats-new
---

## en

- **Building plans (Preview).** **Organization → Areas → Buildings** shows the floors of a building as a drawing with your devices on it, their readings and their active alarms. You draw the rooms over a PNG or JPEG of the floor, publish the plan in versions, copy an earlier version back into the draft, and place devices on the plan. Besides the flat plan there are two 3D views: all floors stacked, or the building with its walls. Members limited to some customers can open a building by its address and see only their own rooms and devices. A building that was published cannot be deleted. A published plan can also show pumps, fans, valves, tanks and pipes with the state their readings give them, in every view; `publishedBuilding` returns them as `equipment` and `pipes`. Where they stand needs the right to see installed positions, and saving plans with equipment has its own switch, off by default. The feature is off until an operator turns on `buildingsPreview.enabled` and `fleetSnapshotScalePreview.enabled` in an upgrade of its own; several floors also need `buildingsPreview.v2Writes`. See [Buildings](../user-guide/buildings.md).

## es

- **Planos de edificios (vista previa).** **Organización → Áreas → Edificios** muestra las plantas de un edificio como dibujo con tus dispositivos, sus lecturas y sus alarmas activas. Dibujas las salas sobre un PNG o JPEG de la planta, publicas el plano por versiones, copias una versión anterior al borrador y colocas dispositivos en el plano. Además del plano en 2D hay dos vistas en 3D: todas las plantas apiladas o el edificio con sus paredes. Los miembros limitados a algunos clientes pueden abrir un edificio por su dirección y solo ven sus propias salas y dispositivos. Un edificio que se ha publicado no se puede eliminar. Un plano publicado también puede mostrar bombas, ventiladores, válvulas, tanques y tuberías con el estado que indican sus lecturas, en todas las vistas; `publishedBuilding` los devuelve como `equipment` y `pipes`. Para ver dónde están necesitas el permiso para consultar las posiciones de instalación, y guardar planos con equipos tiene su propio interruptor, desactivado por defecto. La función está desactivada hasta que un operador activa `buildingsPreview.enabled` y `fleetSnapshotScalePreview.enabled` en una actualización independiente; para tener varias plantas hace falta también `buildingsPreview.v2Writes`. Consulta [Edificios](../user-guide/buildings.md).

## zh-CN

- **建筑平面图（预览）。** **组织 → 区域 → 建筑**以图纸形式显示建筑的各个楼层，包括其中的设备、读数和活动告警。你在楼层的 PNG 或 JPEG 图片上绘制房间，按版本发布平面图，将较早的版本复制回草稿，并在平面图上放置设备。除平面图外，还有两种 3D 视图：分层堆叠的所有楼层，或带墙体的建筑。仅限部分客户的成员可以通过地址打开建筑，并且只能看到属于自己的房间和设备。已发布的建筑无法删除。已发布的平面图还可以在所有视图中显示泵、风机、阀门、储罐和管道，以及由读数得出的状态；`publishedBuilding` 通过 `equipment` 和 `pipes` 返回它们。查看它们的位置需要安装位置读取权限；保存包含机械设备的平面图有单独的开关，默认关闭。该功能默认关闭，需要运维人员通过一次独立升级启用 `buildingsPreview.enabled` 和 `fleetSnapshotScalePreview.enabled`；多个楼层还需要 `buildingsPreview.v2Writes`。参见[建筑](../user-guide/buildings.md)。
