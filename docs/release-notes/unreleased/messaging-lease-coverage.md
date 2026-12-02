---
section: whats-new
---

## en

- **Lease dashboard coverage.** The messaging dashboard's “Leases nobody holds” and “Leases held” panels show **Unknown** while not every pod reports lease metrics, including during a rolling upgrade from an older version. A zero ownership verdict requires complete reporting and an available deployment replica count.

## es

- **Cobertura del panel de concesiones.** Los paneles “Leases nobody holds” y “Leases held” del dashboard de mensajería muestran **Unknown** mientras no todos los pods comuniquen las métricas de concesiones, incluso durante una actualización gradual desde una versión anterior. Para indicar que no hay propietarios, todos los pods deben informar y el número de réplicas del despliegue debe estar disponible.

## zh-CN

- **租约仪表板覆盖情况。** 当并非所有 Pod 都上报租约指标时，消息仪表板的“Leases nobody holds”和“Leases held”面板会显示 **Unknown**，包括从旧版本滚动升级期间。只有在所有 Pod 均上报指标且部署副本数可用时，面板才会判定租约持有数为零。
