---
section: whats-new
---

## en

- **Long latest STRING readings are stored off the hot row.** Device state now keeps a STRING reading longer than 1024 bytes in a separate table linked by a digest, and clears the copy on the main latest-readings row. A device that reports changing long text, up to the 4096-byte limit, no longer rewrites out-of-line storage on the table every reading updates, which keeps write latency down and stops that table growing with every change. Repeating the same text writes nothing, and text of 1024 bytes or less stays on the main row. GraphQL, MCP and dashboards return the same full text as before. Copies that are no longer referenced are removed by the existing background cleanup. Nothing needs to be configured, and a long reading stored by the previous release moves the next time it is reported. Device-state pods of the previous release read the new layout, so a rolling upgrade serves full text throughout.

## es

- **Las lecturas STRING actuales largas se guardan fuera de la fila principal.** El estado del dispositivo guarda ahora una lectura STRING de más de 1024 bytes en una tabla aparte vinculada por un resumen, y elimina la copia de la fila principal de lecturas actuales. Un dispositivo que informa texto largo cambiante, hasta el límite de 4096 bytes, ya no reescribe almacenamiento fuera de línea en la tabla que actualiza cada lectura, lo que mantiene baja la latencia de escritura y evita que esa tabla crezca con cada cambio. Repetir el mismo texto no escribe nada, y el texto de 1024 bytes o menos se queda en la fila principal. GraphQL, MCP y los paneles devuelven el mismo texto completo que antes. La limpieza en segundo plano existente elimina las copias que ya no se referencian. No hay que configurar nada, y una lectura larga guardada por la versión anterior se traslada la próxima vez que se informa. Los pods de estado del dispositivo de la versión anterior leen la nueva disposición, por lo que una actualización progresiva sirve el texto completo en todo momento.

## zh-CN

- **较长的最新 STRING 读数改为存储在主行之外。** 设备状态现在将长度超过 1024 字节的 STRING 读数保存在通过摘要关联的独立表中，并清空最新读数主行中的副本。持续上报变化的长文本（最多 4096 字节）的设备，不再在每次读数都会更新的表上重写行外存储，从而降低写入延迟，并避免该表随每次变化而增长。重复相同的文本不会产生任何写入，1024 字节及以下的文本仍保留在主行中。GraphQL、MCP 和仪表板返回与之前完全相同的完整文本。不再被引用的副本由现有的后台清理任务删除。无需任何配置，上一版本存储的长读数会在下次上报时迁移。上一版本的设备状态 Pod 能够读取新的存储布局，因此滚动升级期间始终返回完整文本。
