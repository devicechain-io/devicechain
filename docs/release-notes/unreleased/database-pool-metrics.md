---
section: whats-new
---

## en

- **Database connection pools are visible.** Every service with a relational database now exports its connection pool's own statistics, read at each scrape: open, in-use, idle and maximum connections, and counters of how often and for how long callers waited for a connection. The `pool` label tells a service's own database from a shard or guest connection. A rising `db_pool_wait_duration_seconds_total` rate while in-use connections sit at the maximum means the pool is too small for the work. See [Database connection pools](./metrics-reference.md#database-pools).

## es

- **Los grupos de conexiones a la base de datos son visibles.** Todo servicio con base de datos relacional exporta ahora las estadísticas de su propio grupo de conexiones, leídas en cada recogida: conexiones abiertas, en uso, libres y máximas, y contadores de cuántas veces y durante cuánto tiempo los llamantes esperaron una conexión. La etiqueta `pool` distingue la base de datos propia del servicio de una conexión de fragmento o de invitado. Una tasa creciente de `db_pool_wait_duration_seconds_total` mientras las conexiones en uso están en el máximo significa que el grupo es demasiado pequeño para el trabajo. Consulte [Grupos de conexiones a la base de datos](./metrics-reference.md#database-pools).

## zh-CN

- **数据库连接池现已可见。** 每个带关系型数据库的服务现在都会导出其连接池自身的统计信息，在每次抓取时读取：打开、使用中、空闲和最大连接数，以及调用方等待连接的次数和时长计数器。`pool` 标签区分服务自己的数据库与分片或访客连接。若在使用中的连接处于最大值时 `db_pool_wait_duration_seconds_total` 的速率上升，说明连接池对当前工作而言太小。参见[数据库连接池](./metrics-reference.md#database-pools)。
