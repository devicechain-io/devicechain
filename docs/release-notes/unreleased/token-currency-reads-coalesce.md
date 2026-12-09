---
section: whats-new
---

## en

- **Token checks can run more reads at once without asking the database more often.** Before
  resolving an event, device-management confirms that the sending device still holds its token,
  batching the checks a tenant has waiting into one database read. A tenant's first two reads at a
  time still start at once, and while they run, further checks wait for one of them to return, as
  before. The exception is when every event resolver is already waiting on that tenant, so that no
  further check could join the batch. In that case the read starts at once with the same checks
  the next return would have read together. It also starts at once when the batch is already full.
  A tenant may run further reads up to every read slot of the pod but one. A further read never
  splits checks that would have been read together before. One busy tenant can no longer take every read slot of a pod
  with a small pool. A freed slot goes to the waiting tenant with the fewest reads running, and a
  tenant passed over too often goes first, so no tenant is passed over indefinitely. Two new
  metrics describe the reads: `resolve_token_reads_started_total` by `reason` (`first`,
  `all_waiting`, `full_batch`) and the `resolve_token_read_devices` histogram of devices per read.
  The guarantee is unchanged: every check is answered by a read that started after the check was
  made. There is no setting to change.

## es

- **Las comprobaciones de token pueden ejecutar más lecturas a la vez sin consultar la base de
  datos con más frecuencia.** Antes de resolver un evento, device-management confirma que el
  dispositivo emisor aún posee su token y agrupa en una sola lectura de base de datos las
  comprobaciones que un inquilino tiene pendientes. Las dos primeras lecturas simultáneas de un
  inquilino siguen empezando de inmediato y, mientras se ejecutan, las demás comprobaciones esperan
  a que una de ellas termine, como antes. La excepción es cuando todos los resolutores de eventos
  ya están esperando a ese inquilino, de modo que ninguna otra comprobación podría unirse al lote.
  En ese caso la lectura empieza de inmediato con las mismas comprobaciones que la siguiente lectura
  en terminar habría leído juntas. También empieza de inmediato cuando el lote ya está lleno. Un
  inquilino puede ejecutar lecturas adicionales hasta ocupar todas las ranuras de lectura del pod
  menos una. Una lectura adicional nunca separa comprobaciones que antes se habrían leído
  juntas. Un inquilino activo ya no
  puede ocupar todas las ranuras de lectura de un pod con un pool pequeño. Una ranura liberada pasa
  al inquilino en espera con menos lecturas en curso, y un inquilino relegado demasiadas veces pasa
  primero, de modo que ningún inquilino queda relegado indefinidamente. Dos métricas nuevas
  describen las lecturas: `resolve_token_reads_started_total` por `reason` (`first`,
  `all_waiting`, `full_batch`) y el histograma `resolve_token_read_devices` de dispositivos por
  lectura. La garantía no cambia: cada comprobación se responde con una lectura que empezó después
  de hacerse la comprobación. No hay ningún ajuste que cambiar.

## zh-CN

- **令牌检查可以同时进行更多读取，而不会更频繁地查询数据库。** 在解析事件之前，device-management
  会确认发送设备仍持有其令牌，并将一个租户正在等待的检查合并为一次数据库读取。租户同时进行的前两次读取仍会立即开始；
  在它们进行期间，其余检查会像以前一样等待其中一次读取返回。例外情况是所有事件解析器都已在等待该租户，
  因而不会再有检查加入该批次。此时读取会立即开始，所含检查与下一次返回时本会一并读取的检查相同。
  批次已满时，读取也会立即开始。租户最多可占用 pod 除一个之外的全部读取槽位来进行额外读取。
  额外读取绝不会拆分以前本会一并读取的检查。在连接池较小的 pod 上，单个繁忙租户不再能占用全部读取槽位。
  释放的槽位会交给正在进行的读取最少的等待租户，被跳过次数过多的租户则优先，因此任何租户都不会被无限期跳过。
  两个新指标描述这些读取：按 `reason`（`first`、`all_waiting`、`full_batch`）统计的
  `resolve_token_reads_started_total`，以及每次读取设备数的直方图 `resolve_token_read_devices`。
  保证不变：每次检查都由在该检查发起之后才开始的读取来回答。无需修改任何设置。
