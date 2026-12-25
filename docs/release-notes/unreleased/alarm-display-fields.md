---
section: whats-new
---

## en

- **Alarm display fields in GraphQL.** Clients can request the alarm name from the rule, the metric and unit of the last reading, and the device's current name. These fields require tenant-wide `device:read` in addition to access to the alarm. Older records may lack rule or reading details.

## es

- **Campos de visualización de alarmas en GraphQL.** Los clientes pueden solicitar el nombre de la alarma definido en la regla, la métrica y la unidad de la última lectura y el nombre actual del dispositivo. Para consultar estos campos se requiere `device:read` para todo el inquilino, además de acceso a la alarma. Los registros antiguos pueden carecer de detalles de la regla o de la lectura.

## zh-CN

- **GraphQL 告警显示字段。** 客户端可以查询规则中定义的告警名称、最近一次读数的指标和单位，以及设备的当前名称。查询这些字段除了需要访问告警的权限，还需要租户范围的 `device:read`。旧记录可能缺少规则或读数详情。
