---
section: before-upgrade
---

## en

- **Writes can pause while the upgrade installs control guards.** The upgrade adds triggers and changes policy checks while the previous release keeps writing. It looks for a quiet moment first, then queues for up to one second at a time. As the migration deadline approaches it can wait for up to eight seconds per attempt. Policy reads can also pause while the checks change. Schedule the upgrade outside your largest batch jobs to reduce these pauses. Most writes only take longer. A few operations have a shorter limit of their own. Bulk changes and background work try again by themselves. Placing or releasing a control hold can fail with "control claims are busy; nothing was changed", and approving an agent's command can report that another decision landed at the same time: repeat the request. A device that polls for commands over HTTP can get an error once, and gets its commands on the next poll.

- **Upgrade from v1.18.0.** Databases built from intermediate revisions of the main branch are unsupported. Adding columns can pause reads and writes for up to eight seconds per lock attempt. Each change to a query’s result columns can cause one PostgreSQL `0A000` error per cached statement on a v1.18.0 connection. `device_credentials` changes twice, so a credential query can fail once after each change. Retry the whole operation, including any interrupted certificate renewal or fleet update. If the upgrade stops during the credential backfill, the next start repeats the entire backfill.

## es

- **Las escrituras pueden detenerse mientras la actualización instala las protecciones de control.** La actualización añade disparadores y cambia las restricciones de las políticas mientras la versión anterior sigue escribiendo. Primero busca un momento sin escrituras y después espera hasta un segundo cada vez. Al acercarse el plazo de la migración, puede esperar hasta ocho segundos por intento. Las lecturas de políticas también pueden detenerse mientras cambian las restricciones. Para reducir estas pausas, actualiza fuera del horario de tus lotes más grandes. La mayoría de las escrituras solo tardan más. Algunas operaciones tienen un límite propio más corto. Los cambios masivos y el trabajo en segundo plano se reintentan solos. Crear o liberar una retención de control puede fallar con «control claims are busy; nothing was changed», y aprobar el comando de un agente puede indicar que otra decisión llegó al mismo tiempo: repite la solicitud. Un dispositivo que consulta sus comandos por HTTP puede recibir un error una vez y obtiene los comandos en la siguiente consulta.

- **Actualiza desde v1.18.0.** No se admiten bases de datos creadas con revisiones intermedias de la rama principal. Al añadir columnas, las lecturas y escrituras pueden detenerse hasta ocho segundos por intento de bloqueo. Cada cambio en las columnas del resultado puede provocar un error `0A000` de PostgreSQL por sentencia en caché en cada conexión de v1.18.0. La tabla `device_credentials` cambia dos veces, por lo que una consulta de credenciales puede fallar una vez tras cada cambio. Repite la operación completa, incluida cualquier renovación de certificado o actualización de flota interrumpida. Si se interrumpe el relleno de datos históricos de credenciales, se repetirá íntegramente en el siguiente inicio.

## zh-CN

- **升级安装控制保护机制时，写入可能会短暂停顿。** 在旧版本继续写入的同时，升级会添加触发器并更改策略约束。升级会先寻找没有写入的时刻，然后排队等待，每次最多一秒。临近迁移截止时间时，每次尝试最多可等待八秒。更改约束时，策略读取也可能短暂停顿。请避开最大的批处理任务进行升级，以减少停顿。大多数写入只是耗时更长。少数操作自身的时限更短。批量变更和后台任务会自动重试。设置或解除控制保持可能会失败并提示“control claims are busy; nothing was changed”，批准代理的命令时可能会提示同时有另一个决定：请重新提交请求。通过 HTTP 轮询命令的设备可能会收到一次错误，并在下一次轮询时获取命令。

- **请从 v1.18.0 升级。** 不支持从主分支中间版本创建的数据库升级。添加列时，每次尝试获取锁都可能使读写暂停最多八秒。在 v1.18.0 的每个连接上，查询结果列每变更一次，每条受影响的缓存语句都可能触发一次 PostgreSQL `0A000` 错误。`device_credentials` 表的结构会变更两次，因此凭据查询在每次变更后都可能失败一次。请重试整个操作，包括中断的证书续期或设备群更新。如果升级在凭据回填期间中断，下次启动时将重新执行整个回填。
