---
section: before-upgrade
---

## en

- **The upgrade builds one small index on the attribute table; attribute writes pause while it builds.** The first updated device-management pod adds an index over the soft-deleted rows of `entity_attributes`, so that a tenant's orphaned-attribute check, which the bulk-change readiness answer and the start of a bulk change run, reads only that tenant's rows. Reads continue during the build, but writes to device and asset attributes wait until it finishes. The build reads the whole table once: on 8.7 million attribute rows (about 1.2 million devices with seven attributes each, 2.5 GB) it took under 2 seconds with the table in memory. Expect a pause of a few seconds at 1 million devices, longer when the table has to be read from slow storage.

## es

- **La actualización crea un índice pequeño en la tabla de atributos; las escrituras de atributos se detienen mientras se crea.** El primer pod de device-management actualizado añade un índice sobre las filas eliminadas lógicamente de `entity_attributes`, para que la comprobación de atributos huérfanos de un tenant, que ejecutan la respuesta de preparación de cambios masivos y el inicio de un cambio masivo, lea solo las filas de ese tenant. Las lecturas continúan durante la creación, pero las escrituras de atributos de dispositivos y activos esperan hasta que termine. La creación lee la tabla completa una vez: sobre 8,7 millones de filas de atributos (unos 1,2 millones de dispositivos con siete atributos cada uno, 2,5 GB) tardó menos de 2 segundos con la tabla en memoria. Cuente con una pausa de unos pocos segundos con 1 millón de dispositivos, más larga si la tabla debe leerse desde un almacenamiento lento.

## zh-CN

- **升级会在属性表上创建一个小索引；创建期间属性写入会暂停。** 第一个完成更新的 device-management Pod 会在 `entity_attributes` 中已软删除的行上添加一个索引，使租户的孤立属性检查（批量变更就绪性应答和批量变更启动时都会执行）只读取该租户自己的行。创建期间读取不受影响，但设备和资产属性的写入会等待创建完成。创建过程会完整读取该表一次：在 870 万行属性数据（约 120 万台设备，每台七个属性，2.5 GB）上，表已在内存中时耗时不到 2 秒。对于 100 万台设备，预计会暂停几秒钟；如果需要从较慢的存储读取该表，暂停时间会更长。
