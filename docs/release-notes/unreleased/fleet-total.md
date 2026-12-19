---
section: whats-new
---

## en

- **Fleet total widget.** A new Fleet total widget totals one measurement across a device group, a device type or a customer: its sum, average, minimum, maximum or the number of devices reporting, from each device's latest reading, in the unit the platform reports. The total covers only the devices the viewer may see, and the card says how many that is ("48 of 50 devices, 2 stale") and when the result was calculated; when nothing contributes it says "No data", never 0, and a refused total says why and shows no number. Boards without one are unchanged, and the stat card is exactly as it was. A viewer older than this release shows a fleet total as an unsupported widget, never as a number, and a board holding one cannot be published as a public link. For people who embed the packages: `DatasourceSelector` and `DatasourceSelectorKind` now include `fleet`, and `WidgetType` now includes `fleet-total`. Add these cases to exhaustive switches.

## es

- **Widget Total de flota.** Un nuevo widget Total de flota totaliza una medición en un grupo de dispositivos, un tipo de dispositivo o un cliente: su suma, promedio, mínimo, máximo o el número de dispositivos con lectura, a partir de la última lectura de cada dispositivo y en la unidad que informa la plataforma. El total abarca solo los dispositivos que el espectador puede ver, y la tarjeta indica cuántos son («48 de 50 dispositivos, 2 desactualizados») y cuándo se calculó el resultado; cuando ninguno aporta, dice «Sin datos», nunca 0, y un total rechazado explica el motivo y no muestra ningún número. Los paneles sin él no cambian, y la tarjeta de estadística queda exactamente como era. Un visor anterior a esta versión muestra un total de flota como un widget no compatible, nunca como un número, y un panel que contenga uno no se puede publicar como enlace público. Para quienes incrustan los paquetes: `DatasourceSelector` y `DatasourceSelectorKind` ahora incluyen `fleet`, y `WidgetType` incluye `fleet-total`. Añada estos casos a los `switch` exhaustivos.

## zh-CN

- **设备群总计组件。** 新的“设备群总计”组件可以对一个设备组、设备类型或客户中的某个测量项做汇总：根据每台设备的最新读数，得出总和、平均值、最小值、最大值或有读数的设备数，单位与平台上报的一致。总计只涵盖查看者有权查看的设备，卡片会说明数量（“48 / 50 台设备，2 台已过期”）以及计算结果的时间；没有任何设备有贡献时显示“暂无数据”，绝不显示 0；总计被拒绝时会说明原因且不显示数字。没有这种组件的仪表板不受影响，统计卡片与之前完全一致。早于本版本的查看端会把设备群总计显示为不受支持的组件，而不会显示成数字，包含它的仪表板不能发布为公开链接。对于嵌入这些软件包的开发者：`DatasourceSelector` 和 `DatasourceSelectorKind` 新增了 `fleet`，`WidgetType` 新增了 `fleet-total`。请在穷举 `switch` 中添加这些分支。
