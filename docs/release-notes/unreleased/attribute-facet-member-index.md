---
section: before-upgrade
---

## en

- **The upgrade rebuilds the attribute value index, and attribute writes pause while it builds.** The first updated device-management pod replaces the index that dynamic group selectors use to match an attribute value with one that also orders each value's devices, so that a page of a configuration-key observation reads from its cursor instead of reading the whole group on every page. Reads continue during the build, but writes to device and asset attributes wait until it finishes. Unlike a small index, this one holds an entry for every live attribute row: on 5 million attribute rows it took 37 seconds on 4 cores with the table in memory. Expect a pause of up to about a minute at 1 million devices with seven attributes each, longer when the table has to be read from slow storage. If a stored attribute value is too large for the new index, the pod logs a warning naming `ix_entity_attributes_facet_member`, keeps the existing index and starts normally; every answer is the same, and only those pages stay slower.

## es

- **La actualización reconstruye el índice de valores de atributos, y las escrituras de atributos se detienen mientras se crea.** El primer pod de device-management actualizado sustituye el índice que usan los selectores de grupos dinámicos para comparar el valor de un atributo por otro que además ordena los dispositivos de cada valor, de modo que una página de una observación de clave de configuración lee a partir de su cursor en lugar de leer el grupo completo en cada página. Las lecturas continúan durante la creación, pero las escrituras de atributos de dispositivos y activos esperan hasta que termine. A diferencia de un índice pequeño, este contiene una entrada por cada fila de atributo activa: sobre 5 millones de filas de atributos tardó 37 segundos en 4 núcleos con la tabla en memoria. Cuente con una pausa de hasta alrededor de un minuto con 1 millón de dispositivos de siete atributos cada uno, más larga si la tabla debe leerse desde un almacenamiento lento. Si un valor de atributo almacenado es demasiado grande para el nuevo índice, el pod registra una advertencia que nombra `ix_entity_attributes_facet_member`, conserva el índice existente y arranca con normalidad; todas las respuestas son las mismas y solo esas páginas siguen siendo más lentas.

## zh-CN

- **升级会重建属性值索引；创建期间属性写入会暂停。** 第一个完成更新的 device-management Pod 会把动态分组选择器用于匹配属性值的索引，替换为一个同时按设备排序每个取值的索引，使配置键观测的分页从游标处开始读取，而不是每一页都读取整个分组。创建期间读取不受影响，但设备和资产属性的写入会等待创建完成。与小索引不同，该索引为每一行有效属性都保存一个条目：在 500 万行属性数据上，表已在内存中时，用 4 个核心耗时 37 秒。对于 100 万台、每台七个属性的设备，预计暂停最长约一分钟；如果需要从较慢的存储读取该表，暂停时间会更长。如果某个已存储的属性值对新索引来说过大，Pod 会记录一条指明 `ix_entity_attributes_facet_member` 的警告，保留现有索引并正常启动；所有应答都保持不变，只有这些分页仍然较慢。
