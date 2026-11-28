---
section: whats-new
---

## en

- **Groundwork for leaner latest STRING readings.** Device state now also stores text longer than 256 bytes in a separate digest-linked table, skipping the write when the text is unchanged, and can serve the reading from it. In this release the text is still kept inline as well, so the storage saving does not arrive yet: it arrives in a later release, which stops writing long text inline. GraphQL, MCP and dashboards return the same full text, up to 4096 bytes.

## es

- **Preparación para lecturas STRING actuales más ligeras.** El estado del dispositivo ahora también guarda los textos de más de 256 bytes en una tabla aparte vinculada por resumen, omite la escritura cuando el texto no cambia y puede servir la lectura desde ella. En esta versión el texto se sigue conservando también en la fila principal, por lo que el ahorro de almacenamiento todavía no llega: llegará en una versión posterior, que dejará de escribir los textos largos en la fila principal. GraphQL, MCP y los paneles devuelven el mismo texto completo, hasta 4096 bytes.

## zh-CN

- **为更精简的最新 STRING 读数存储做准备。** 设备状态现在还会将超过 256 字节的文本另存到一张通过摘要关联的独立表中，文本未变时跳过写入，并可从中提供读数。本版本中文本仍同时保留在主行，因此存储上的节省尚未体现：它将在后续版本中实现，届时将不再把长文本写入主行。GraphQL、MCP 和仪表板仍返回完全相同的完整文本，最大为 4096 字节。
