---
section: before-upgrade
---

## en

- **Known issue: sustained ingest tops out near 14,000 events per second per device-management deployment.** Every ingested event is checked against the device's current token in a database query, so a single device-management deployment does not yet sustain 20,000 events per second with that check on. Our measured ceiling was about 14,000 events per second. Version 1.12.0 behaves the same way, so upgrading does not make it worse. If you expect sustained rates above 14,000 events per second, plan capacity accordingly. A fix is planned for a later release.

## es

- **Problema conocido: la ingesta sostenida alcanza su techo cerca de 14 000 eventos por segundo por despliegue de device-management.** Cada evento ingerido se comprueba contra el token vigente del dispositivo mediante una consulta a la base de datos, por lo que un único despliegue de device-management aún no sostiene 20 000 eventos por segundo con esa comprobación activa. El techo que medimos fue de unos 14 000 eventos por segundo. La versión 1.12.0 se comporta igual, así que actualizar no lo empeora. Si espera tasas sostenidas superiores a 14 000 eventos por segundo, dimensione la capacidad en consecuencia. Hay una corrección planificada para una versión posterior.

## zh-CN

- **已知问题：每个 device-management 部署的持续摄入上限约为每秒 14,000 个事件。** 每个摄入的事件都会通过一次数据库查询，对照设备的当前令牌进行检查，因此在启用该检查时，单个 device-management 部署尚不能持续承载每秒 20,000 个事件。我们实测的上限约为每秒 14,000 个事件。1.12.0 版本表现相同，因此升级不会使情况变差。如果您预期持续速率超过每秒 14,000 个事件，请相应规划容量。修复计划在后续版本中提供。
