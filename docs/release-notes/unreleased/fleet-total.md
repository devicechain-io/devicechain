---
section: whats-new
---

## en

- **Fleet total widget and latest-reading API.** Summarize the latest readings for one measurement across a device group, device type or customer. In the widget, choose sum, average, minimum, maximum or count of reporting devices. The card covers devices the viewer can access and shows when it calculated the result. For example, 48 of 50 devices contributed and two had stale readings. With no usable readings, the card shows “No data.” Older viewers show the widget as unsupported. Public links cannot show fleet totals.
  - The device-state API's `fleetLatestMeasurement` returns statistics for the caller's visible devices and counts readings that contributed, were stale or were missing. During rollout, old pods reject the query. A newer pod that cannot verify the full roster returns a stable error code instead of a partial result.

## es

- **Widget de totales de flota y API de últimas lecturas.** Resume las últimas lecturas de una medición por grupo de dispositivos, tipo de dispositivo o cliente. En el widget puedes elegir la suma, el promedio, el mínimo, el máximo o el número de dispositivos que informan. La tarjeta abarca los dispositivos a los que puede acceder el usuario e indica cuándo se calculó el resultado. Por ejemplo, pueden contribuir 48 de 50 dispositivos y quedar dos con lecturas antiguas. Si no hay lecturas utilizables, la tarjeta muestra «Sin datos». Los visores antiguos indican que el widget no es compatible. Los enlaces públicos no admiten totales de flota.
  - `fleetLatestMeasurement`, en la API de estado de dispositivos, devuelve estadísticas de los dispositivos visibles para quien realiza la consulta y cuenta las lecturas incluidas, antiguas y ausentes. Durante el despliegue, los pods antiguos rechazan la consulta. Si un pod nuevo no puede verificar la lista completa de dispositivos, devuelve un código de error estable en vez de un resultado parcial.

## zh-CN

- **设备群汇总组件和最新读数 API。** 汇总某一测量项在一个设备组、设备类型或客户范围内的最新读数。组件可显示总和、平均值、最小值、最大值或上报设备数。卡片仅涵盖查看者可访问的设备，并显示结果的计算时间。例如，50 台设备中有 48 台的读数参与计算，另外两台的读数已过时。没有可用读数时，卡片显示“无数据”。旧版查看器会显示该组件不受支持。公开链接无法显示设备群汇总。
  - 设备状态 API 的 `fleetLatestMeasurement` 返回调用者可见设备的统计数据，并统计参与计算、已过时和缺失的读数。滚动部署期间，旧 Pod 会拒绝该查询。如果较新的 Pod 无法验证完整的设备清单，则会返回稳定的错误代码，不会返回部分结果。
