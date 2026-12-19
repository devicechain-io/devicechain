---
section: whats-new
---

## en

- The device-state API can now total the latest numeric readings for a device group, device type, or customer. Results cover the devices visible to the caller and show how many readings contributed, were stale, or were missing.
- During a rolling upgrade, a pod that predates this query rejects it, and a newer device-state pod that cannot get a complete roster from device-management refuses with a stable error code instead of a partial total.

## es

- La API de estado de dispositivos ya puede agregar las últimas lecturas numéricas de un grupo de dispositivos, un tipo de dispositivo o un cliente. Los resultados abarcan los dispositivos visibles para quien realiza la consulta e indican cuántas lecturas se incluyeron, caducaron o faltaban.
- Durante una actualización gradual, un pod anterior a esta consulta la rechaza, y un pod más reciente de estado de dispositivos que no obtiene una lista completa de gestión de dispositivos responde con un código de error estable en lugar de un total parcial.

## zh-CN

- 设备状态 API 现在可以汇总设备组、设备类型或客户的最新数值读数。结果仅涵盖调用者可见的设备，并显示参与汇总、已过期和缺失的读数数量。
- 滚动升级期间，早于此查询的实例会拒绝该请求；较新的设备状态实例若无法从设备管理获得完整的设备清单，会返回稳定的错误代码，而不是部分汇总。
