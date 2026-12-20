---
section: whats-new
---

## en

- **Alarm display fields.** GraphQL clients can request the authored alarm name, the metric and unit of the last reading, and the device's current name. These fields require tenant-wide `device:read` in addition to access to the alarm. Older alarm records may lack the rule and reading details. Alarm tables and incident timelines on dashboards show the name, device and unit when present and keep showing the alarm key otherwise, including against a service that has not been upgraded yet.
- **Use the alarm key if the name is missing during the rollout.** When a v1.18 pod records an alarm update from a rule, the name and reading details can become unavailable. The Console home page and dashboard alarm widgets show the alarm key when the name is missing. A new raise recorded by v2.0 with rule details restores the name. The metric and unit can return with a raise that includes a reading. Alarms continue to raise and clear as usual.

## es

- **Campos de presentación de alarmas.** Los clientes de GraphQL pueden solicitar el nombre configurado de la alarma, la métrica y la unidad de la última lectura y el nombre actual del dispositivo. Además del acceso a la alarma, estos campos requieren el permiso `device:read` en todo el inquilino. Es posible que algunas alarmas antiguas carezcan de los detalles de la regla y la lectura. Las tablas de alarmas y las líneas de tiempo de incidentes de los paneles muestran el nombre, el dispositivo y la unidad cuando existen y, en caso contrario, siguen mostrando la clave de la alarma, incluso con un servicio que aún no se ha actualizado.
- **Usa la clave de la alarma si falta el nombre durante el despliegue.** Cuando un pod de v1.18 registra una actualización de alarma procedente de una regla, el nombre y los detalles de la lectura pueden dejar de mostrarse. La página de inicio de la consola y los widgets de alarmas muestran la clave si falta el nombre. El nombre vuelve cuando v2.0 registra una nueva activación con los detalles de la regla. La métrica y la unidad pueden volver cuando una activación incluye una lectura. Las alarmas siguen activándose y resolviéndose como de costumbre.

## zh-CN

- **告警显示字段。** GraphQL 客户端可以查询配置的告警名称、最近一次读数的指标和单位，以及设备的当前名称。除了访问告警的权限，还需要租户范围内的 `device:read` 权限。较早的告警记录可能缺少规则和读数详情。看板上的告警表和事件时间线会在有值时显示名称、设备和单位，否则继续显示告警键，即使连接的服务尚未升级也是如此。
- **滚动升级期间，如果缺少告警名称，请使用告警键。** v1.18 Pod 记录由规则引发的告警更新后，名称和读数详情可能暂时无法显示。缺少名称时，控制台首页和仪表板告警组件会显示告警键。v2.0 记录带有规则详情的新触发后，名称会恢复显示。触发时如果有读数，也可以恢复显示指标和单位。告警仍会照常触发和解除。
