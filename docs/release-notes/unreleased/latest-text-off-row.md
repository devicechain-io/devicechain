---
section: whats-new
---

## en

- **Device state reduces write overhead for long STRING readings.** Latest readings longer than 1,024 bytes now store their text in a separate table. This avoids rewriting PostgreSQL TOAST data on the main readings table when devices repeatedly report changing text up to the 4,096-byte limit. Repeating the same long value leaves the stored text untouched while the latest reading timestamp can advance. GraphQL, MCP, and dashboards continue to return the full text. Device-state pods running v1.12 can read the new layout during a rolling upgrade. In v1.13, queries report an error if the referenced text is missing or its digest differs from the one on the reading.

## es

- **El estado del dispositivo reduce el coste de escritura de las lecturas STRING largas.** El texto de las últimas lecturas que superan los 1024 bytes se guarda ahora en una tabla aparte. Así se evita reescribir datos TOAST de PostgreSQL en la tabla principal cuando los dispositivos envían repetidamente textos que cambian, hasta el límite de 4096 bytes. Si se repite el mismo valor largo, el texto almacenado se conserva y la marca de tiempo de la última lectura puede avanzar. GraphQL, MCP y los paneles siguen devolviendo el texto completo. Los pods de estado del dispositivo que ejecutan la versión v1.12 pueden leer el nuevo formato durante una actualización progresiva. En la versión v1.13, las consultas devuelven un error si falta el texto referenciado o si su huella digital difiere de la registrada en la lectura.

## zh-CN

- **设备状态降低了较长 STRING 读数的写入开销。** 超过 1024 字节的最新读数会将文本存入独立表。设备连续上报不断变化的文本（上限为 4096 字节）时，主读数表无需重写 PostgreSQL 的 TOAST 数据。重复上报相同的长文本时，已存储的文本保持原样，最新读数的时间戳仍可更新。GraphQL、MCP 和仪表板继续返回完整文本。滚动升级期间，运行 v1.12 的设备状态 Pod 可以读取新的存储布局。在 v1.13 中，如果读数引用的文本缺失，或文本摘要与读数记录的摘要不一致，查询将返回错误。
