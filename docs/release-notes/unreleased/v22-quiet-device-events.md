---
section: whats-new
---

## en

- **A quiet device's event list reads only that device's events.** Before, the list for a device that had sent nothing for a while could read every newer event of the tenant, and it got slower as the tenant grew. The events returned and their order do not change. Lists that are also filtered by customer, area or asset, and lists read by a member limited to some customers, read as before. There is no schema change.

## es

- **La lista de eventos de un dispositivo inactivo solo lee los eventos de ese dispositivo.** Antes, la lista de un dispositivo que llevaba tiempo sin enviar nada podía leer todos los eventos más recientes del tenant y se volvía más lenta a medida que el tenant crecía. Los eventos devueltos y su orden no cambian. Las listas filtradas además por cliente, área o activo, y las que lee un miembro limitado a algunos clientes, se leen como antes. No hay cambios de esquema.

## zh-CN

- **长时间没有上报的设备，其事件列表只读取该设备自己的事件。** 以前，查询一段时间没有发送数据的设备时，可能会读取该租户所有更新的事件，并且随着租户数据增长而变慢。返回的事件及其顺序不变。同时按客户、区域或资产筛选的列表，以及仅能访问部分客户的成员所读取的列表，读取方式与以前相同。没有架构变更。
