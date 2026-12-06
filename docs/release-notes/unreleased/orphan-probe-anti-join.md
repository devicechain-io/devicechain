---
section: whats-new
---

## en

- **The bulk-change readiness check is several times faster on large tenants.** Before a tenant's intents may change devices in bulk, device-management checks that no device attribute is left over from a deleted device. That check now compares the tenant's attributes with the tenant's devices in a single pass instead of looking up one device per attribute row, so a tenant with 500,000 devices is answered in under a second in our measurements rather than taking several seconds and running into the readiness time limit. The upgrade adds one index on the devices table, built without blocking writes.

## es

- **La comprobación de disponibilidad para cambios masivos es varias veces más rápida en inquilinos grandes.** Antes de que las intenciones de un inquilino puedan modificar dispositivos de forma masiva, device-management comprueba que no quede ningún atributo de dispositivo procedente de un dispositivo eliminado. Esa comprobación compara ahora los atributos del inquilino con sus dispositivos en una sola pasada, en lugar de buscar un dispositivo por cada fila de atributo, de modo que un inquilino con 500 000 dispositivos obtiene la respuesta en menos de un segundo en nuestras mediciones, en vez de tardar varios segundos y agotar el tiempo límite de la comprobación. La actualización añade un índice a la tabla de dispositivos, que se construye sin bloquear las escrituras.

## zh-CN

- **大型租户的批量变更就绪检查速度提升数倍。** 在租户的意图可以批量变更设备之前，device-management 会检查是否残留已删除设备的设备属性。该检查现在一次性将租户的属性与租户的设备进行比对，而不再为每一行属性单独查找设备，因此拥有 500,000 台设备的租户在我们的测试中可在一秒内得到结果，而不是耗时数秒并触及就绪检查的时间上限。此次升级会在设备表上新增一个索引，构建过程不会阻塞写入。
