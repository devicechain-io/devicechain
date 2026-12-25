---
section: whats-new
order: 302
---

## en

- **Alarms are named the same way everywhere.** The Alarms page, the Alarms tab on a device, dashboards and Home show the alarm's authored name and the device's name. The alarm key and the device token show only when there is no name. GraphQL clients can request the alarm name, the metric and unit of the last reading, and the device's name. That needs tenant-wide `device:read` in addition to access to the alarm. Alarms from before the upgrade may lack these details until they are raised again.

## es

- **Las alarmas se nombran igual en todas partes.** La página de alarmas, la pestaña de alarmas de un dispositivo, los paneles y el inicio muestran el nombre definido de la alarma y el nombre del dispositivo. La clave de la alarma y el token del dispositivo solo aparecen cuando no hay nombre. Los clientes de GraphQL pueden solicitar el nombre de la alarma, la métrica y la unidad de la última lectura y el nombre del dispositivo. Para ello se requiere `device:read` para todo el inquilino, además de acceso a la alarma. Las alarmas anteriores a la actualización pueden carecer de estos detalles hasta que se vuelvan a activar.

## zh-CN

- **告警在各处使用相同的名称。** 告警页面、设备上的“告警”选项卡、仪表板和主页都显示告警的自定义名称和设备名称。只有在没有名称时，才显示告警键和设备令牌。GraphQL 客户端可以查询告警名称、最近一次读数的指标和单位，以及设备名称；除访问告警的权限外，还需要租户范围的 `device:read`。升级之前的告警在再次触发之前可能缺少这些详情。
