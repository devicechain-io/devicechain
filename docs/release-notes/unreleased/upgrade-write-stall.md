---
section: before-upgrade
---

## en

- **Writes can pause while the upgrade adds database triggers.** The upgrade adds a trigger to command and device control tables while the previous release keeps writing them. It looks for a quiet moment first, and then waits for the table, for up to one second at a time. If large batches overlap without a break, it waits for longer after 45 seconds. In the extreme case one write to a table can stall for up to 8 seconds, once per table, instead of the upgrade failing. Upgrade outside your largest batch jobs to avoid this. Most writes only take longer. A few operations have a shorter limit of their own. Bulk changes and background work try again by themselves. Placing or releasing a control hold can fail with "control claims are busy; nothing was changed", and approving an agent's command can report that another decision landed at the same time: repeat the request. A device that polls for commands over HTTP can get an error once, and gets its commands on the next poll.

## es

- **Las escrituras pueden detenerse un momento mientras la actualización añade disparadores a la base de datos.** La actualización añade un disparador a las tablas de comandos y de control de dispositivos mientras la versión anterior sigue escribiendo en ellas. Primero busca un momento sin escrituras y después espera la tabla, hasta un segundo cada vez. Si hay lotes grandes que se solapan sin pausa, a partir de los 45 segundos espera más tiempo. En el caso extremo, una escritura en una tabla puede quedar detenida hasta 8 segundos, una vez por tabla, en lugar de que falle la actualización. Para evitarlo, actualiza fuera del horario de tus lotes más grandes. La mayoría de las escrituras solo tardan más. Algunas operaciones tienen un límite propio más corto. Los cambios masivos y el trabajo en segundo plano se reintentan solos. Crear o liberar una retención de control puede fallar con «control claims are busy; nothing was changed», y aprobar el comando de un agente puede indicar que otra decisión llegó al mismo tiempo: repite la solicitud. Un dispositivo que consulta sus comandos por HTTP puede recibir un error una vez y obtiene los comandos en la siguiente consulta.

## zh-CN

- **升级添加数据库触发器时，写入可能会短暂停顿。** 升级会在旧版本继续写入的同时，为命令表和设备控制表添加触发器。它先寻找没有写入的时刻，然后排队等待该表，每次最多一秒。如果大型批次不间断地重叠，45 秒后它会等待更长时间。在极端情况下，对某个表的一次写入最多会停顿 8 秒，每个表一次，而不是让升级失败。要避免这种情况，请避开最大的批处理任务进行升级。大多数写入只是耗时更长。少数操作自身的时限更短。批量变更和后台任务会自动重试。设置或解除控制保持可能会失败并提示“control claims are busy; nothing was changed”，批准代理的命令时可能会提示同时有另一个决定：请重新提交请求。通过 HTTP 轮询命令的设备可能会收到一次错误，并在下一次轮询时获取命令。
