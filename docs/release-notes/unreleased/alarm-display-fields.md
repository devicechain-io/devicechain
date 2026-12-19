---
section: whats-new
---

## en

- **Alarm display fields.** GraphQL clients can request the authored alarm name, the metric and unit of the last reading, and the device's current name. These fields require tenant-wide `device:read` in addition to access to the alarm. Older alarm records may lack the rule and reading details. Alarm tables and incident timelines on dashboards show the name, device and unit when present and keep showing the alarm key otherwise, including against a service that has not been upgraded yet.

## es

- **Campos de presentación de alarmas.** Los clientes de GraphQL pueden solicitar el nombre configurado de la alarma, la métrica y la unidad de la última lectura y el nombre actual del dispositivo. Además del acceso a la alarma, estos campos requieren el permiso `device:read` en todo el inquilino. Es posible que algunas alarmas antiguas carezcan de los detalles de la regla y la lectura. Las tablas de alarmas y las líneas de tiempo de incidentes de los paneles muestran el nombre, el dispositivo y la unidad cuando existen y, en caso contrario, siguen mostrando la clave de la alarma, incluso con un servicio que aún no se ha actualizado.

## zh-CN

- **告警显示字段。** GraphQL 客户端可以查询配置的告警名称、最近一次读数的指标和单位，以及设备的当前名称。除了访问告警的权限，还需要租户范围内的 `device:read` 权限。较早的告警记录可能缺少规则和读数详情。看板上的告警表和事件时间线会在有值时显示名称、设备和单位，否则继续显示告警键，即使连接的服务尚未升级也是如此。
