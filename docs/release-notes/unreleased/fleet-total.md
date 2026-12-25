---
section: whats-new
order: 160
---

## en

- **Fleet total widget and latest-reading API.** Summarize the latest readings of one measurement across a device group, device type or customer: sum, average, minimum, maximum or the number of reporting devices. The card covers the devices the viewer can access, shows when it was calculated and says how many devices contributed, for example 48 of 50 with two stale. Public links cannot show fleet totals.
  - The device-state API's `fleetLatestMeasurement` returns the same statistics and requires `state:read` and `device:read`. It refuses targets with more than 20,000 visible devices and results with unknown or mixed units, and returns an error code instead of a partial result.
  - The device-management API's `fleetMeasurementMembers` lists the visible members and requires `device:read`. Set `cap` from 1 to 20,000. If your access is scoped, query a group or customer within your scope.

## es

- **Widget de totales de flota y API de últimas lecturas.** Resume las últimas lecturas de una medición por grupo de dispositivos, tipo de dispositivo o cliente: suma, promedio, mínimo, máximo o número de dispositivos que informan. La tarjeta abarca los dispositivos a los que puede acceder el usuario, muestra cuándo se calculó e indica cuántos dispositivos contribuyeron, por ejemplo 48 de 50 con dos lecturas antiguas. Los enlaces públicos no admiten totales de flota.
  - `fleetLatestMeasurement`, en la API de estado de dispositivos, devuelve las mismas estadísticas y requiere `state:read` y `device:read`. Rechaza objetivos con más de 20.000 dispositivos visibles y resultados con unidades desconocidas o distintas entre sí, y devuelve un código de error en vez de un resultado parcial.
  - `fleetMeasurementMembers`, en la API de gestión de dispositivos, enumera los miembros visibles y requiere `device:read`. Indica un valor de 1 a 20.000 en `cap`. Si tu acceso está limitado a un ámbito, consulta un grupo o cliente de ese ámbito.

## zh-CN

- **设备群汇总组件和最新读数 API。** 汇总某一测量项在设备组、设备类型或客户范围内的最新读数：总和、平均值、最小值、最大值或上报设备数。卡片涵盖查看者可访问的设备，显示计算时间以及参与计算的设备数，例如 50 台中有 48 台参与，另外两台读数已过时。公开链接无法显示设备群汇总。
  - 设备状态 API 的 `fleetLatestMeasurement` 返回同样的统计数据，需要 `state:read` 和 `device:read` 权限。如果目标包含超过 20,000 台可见设备，或单位未知或不一致，查询会被拒绝，并返回错误代码而不是部分结果。
  - 设备管理 API 的 `fleetMeasurementMembers` 会列出可见成员，需要 `device:read` 权限。请将 `cap` 设为 1 至 20,000 之间的值。如果访问权限有范围限制，请查询范围内的设备组或客户。
