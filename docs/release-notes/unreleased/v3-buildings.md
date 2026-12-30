---
section: whats-new
---

## en

- **Building plans (Preview).** **Organization → Areas → Buildings** shows the floors of a building as a drawing with your devices on it, their readings and their active alarms. You draw the rooms over a PNG or JPEG of the floor, publish the plan in versions, copy an earlier version back into the draft, and place devices on the plan. Besides the flat plan there are two 3D views: all floors stacked, or the building with its walls. Members limited to some customers can open a building by its address and see only their own rooms and devices. A building that was published cannot be deleted. Pumps, tanks and other equipment are not available yet. The feature is off until an operator turns on `buildingsPreview.enabled` and `fleetSnapshotScalePreview.enabled` in an upgrade of its own; several floors also need `buildingsPreview.v2Writes`. See [Buildings](../user-guide/buildings.md).
- **A building on a dashboard (Preview).** The new **Building** widget shows the rooms of a building with their devices, readings and alarms. The dashboard stores only a title and the building's ID, and each viewer sees only the rooms and devices they may see. It shows the current state, and a dashboard that holds one cannot get a public link. See [A building on a dashboard](../user-guide/buildings.md#dashboard).
- **Two npm entry points (Preview).** `@devicechain/widgets/scada` turns a reading into the state of a process symbol, by the same rules as the dashboard widget. `@devicechain/widget-sdk/thresholds` finds the severity band of a value. Neither needs React. See [npm packages](../reference/npm-packages.md).

## es

- **Planos de edificios (vista previa).** **Organización → Áreas → Edificios** muestra las plantas de un edificio como dibujo con tus dispositivos, sus lecturas y sus alarmas activas. Dibujas las salas sobre un PNG o JPEG de la planta, publicas el plano por versiones, copias una versión anterior al borrador y colocas dispositivos en el plano. Además del plano en 2D hay dos vistas en 3D: todas las plantas apiladas o el edificio con sus paredes. Los miembros limitados a algunos clientes pueden abrir un edificio por su dirección y solo ven sus propias salas y dispositivos. Un edificio que se ha publicado no se puede eliminar. Las bombas, los tanques y otros equipos todavía no están disponibles. La función está desactivada hasta que un operador activa `buildingsPreview.enabled` y `fleetSnapshotScalePreview.enabled` en una actualización independiente; para tener varias plantas hace falta también `buildingsPreview.v2Writes`. Consulta [Edificios](../user-guide/buildings.md).
- **Un edificio en un panel (vista previa).** El nuevo widget **Edificio** muestra las salas de un edificio con sus dispositivos, lecturas y alarmas. El panel guarda solo un título y el ID del edificio, y cada persona ve solo las salas y los dispositivos que puede ver. Muestra el estado actual, y un panel que lo contiene no puede tener un enlace público. Consulta [Un edificio en un panel](../user-guide/buildings.md#dashboard).
- **Dos puntos de entrada de npm (vista previa).** `@devicechain/widgets/scada` convierte una lectura en el estado de un símbolo de proceso, con las mismas reglas que el widget de los paneles. `@devicechain/widget-sdk/thresholds` encuentra la banda de severidad de un valor. Ninguno necesita React. Consulta [Paquetes npm](../reference/npm-packages.md).

## zh-CN

- **建筑平面图（预览）。** **组织 → 区域 → 建筑**以图纸形式显示建筑的各个楼层，包括其中的设备、读数和活动告警。你在楼层的 PNG 或 JPEG 图片上绘制房间，按版本发布平面图，将较早的版本复制回草稿，并在平面图上放置设备。除平面图外，还有两种 3D 视图：分层堆叠的所有楼层，或带墙体的建筑。仅限部分客户的成员可以通过地址打开建筑，并且只能看到属于自己的房间和设备。已发布的建筑无法删除。泵、储罐和其他机械设备尚不可用。该功能默认关闭，需要运维人员通过一次独立升级启用 `buildingsPreview.enabled` 和 `fleetSnapshotScalePreview.enabled`；多个楼层还需要 `buildingsPreview.v2Writes`。参见[建筑](../user-guide/buildings.md)。
- **在仪表板上显示建筑（预览）。** 新的**建筑**组件显示建筑的房间及其设备、读数和告警。仪表板只保存标题和建筑的 ID，每位查看者只能看到自己有权查看的房间和设备。它显示当前状态，包含它的仪表板无法创建公开链接。参见[在仪表板上显示建筑](../user-guide/buildings.md#dashboard)。
- **两个 npm 入口点（预览）。** `@devicechain/widgets/scada` 按照与仪表板组件相同的规则，把读数转换为工艺符号的状态。`@devicechain/widget-sdk/thresholds` 确定某个值所在的严重级别区间。两者都不需要 React。参见 [npm 包](../reference/npm-packages.md)。
