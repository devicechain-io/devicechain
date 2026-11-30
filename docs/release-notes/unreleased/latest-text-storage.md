---
section: whats-new
---

## en

- **Groundwork for leaner latest STRING readings.** Device state can read long text from a separate digest-linked table. In this release, writes keep the full text inline only, avoiding a second long-text write. The separate table and reader prepare for a later release, whose writer will store long text off-row and clear the inline copy. GraphQL, MCP and dashboards return the same full text, up to 4096 bytes.

## es

- **Preparación para lecturas STRING actuales más ligeras.** El estado del dispositivo puede leer textos largos desde una tabla aparte vinculada por resumen. En esta versión, las escrituras conservan el texto completo solo en la fila principal y evitan una segunda escritura del texto largo. La tabla aparte y el lector preparan el escritor de una versión posterior, que guardará los textos largos fuera de la fila principal y eliminará la copia en ella. GraphQL, MCP y los paneles devuelven el mismo texto completo, hasta 4096 bytes.

## zh-CN

- **为更精简的最新 STRING 读数存储做准备。** 设备状态可从通过摘要关联的独立表中读取长文本。在本版本中，写入仅在主行保留完整文本，避免再次写入长文本。独立表和读取逻辑为 后续版本的写入方式做好准备，届时长文本将存储在主行之外，并清空主行中的副本。GraphQL、MCP 和仪表板仍返回完全相同的完整文本，最大为 4096 字节。
