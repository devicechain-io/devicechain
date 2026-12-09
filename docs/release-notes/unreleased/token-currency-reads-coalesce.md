---
section: whats-new
---

## en

- **Token checks run more reads at once without asking the database more often.** Before
  resolving an event, device-management confirms that the sending device still holds its token,
  batching the checks a tenant has waiting into one database read. A tenant's first two reads at a
  time still start at once. A tenant may now run further reads, up to every read slot of the pod
  but one, but each further read starts only when it covers at least three distinct devices or its
  oldest check has waited 2 ms, and only while the database answers about as fast as it recently
  has; once reads slow down, a tenant runs its first two reads only, as before. One busy tenant
  can no longer take every read slot of a pod with a small pool, and a freed slot goes to the
  waiting tenant with the fewest reads running, so no tenant is passed over indefinitely. Two new
  metrics describe the reads: `resolve_token_reads_started_total` by `reason` (`first`, `devices`,
  `waited`, `draining`) and the `resolve_token_read_devices` histogram of devices per read. The
  guarantee is unchanged: every check is answered by a read that started after the check was made.
  There is no setting to change.

## es

- **Las comprobaciones de token ejecutan más lecturas a la vez sin consultar la base de datos con
  más frecuencia.** Antes de resolver un evento, device-management confirma que el dispositivo
  emisor aún posee su token y agrupa en una sola lectura de base de datos las comprobaciones que un
  inquilino tiene pendientes. Las dos primeras lecturas simultáneas de un inquilino siguen
  empezando de inmediato. Ahora un inquilino puede ejecutar más lecturas, hasta todas las ranuras de
  lectura del pod menos una, pero cada lectura adicional solo empieza cuando cubre al menos tres
  dispositivos distintos o cuando su comprobación más antigua lleva 2 ms esperando, y solo mientras
  la base de datos responde aproximadamente tan rápido como lo ha hecho recientemente; cuando las
  lecturas se ralentizan, el inquilino ejecuta solo sus dos primeras lecturas, como antes. Un
  inquilino activo ya no puede ocupar todas las ranuras de lectura de un pod con un pool pequeño, y
  una ranura liberada pasa al inquilino en espera con menos lecturas en curso, de modo que ningún
  inquilino queda relegado indefinidamente. Dos métricas nuevas describen las lecturas:
  `resolve_token_reads_started_total` por `reason` (`first`, `devices`, `waited`, `draining`) y el
  histograma `resolve_token_read_devices` de dispositivos por lectura. La garantía no cambia: cada
  comprobación se responde con una lectura que empezó después de hacerse la comprobación. No hay
  ningún ajuste que cambiar.

## zh-CN

- **令牌检查可同时进行更多读取，而不会更频繁地查询数据库。** 在解析事件之前，device-management
  会确认发送设备仍持有其令牌，并将一个租户正在等待的检查合并为一次数据库读取。租户同时进行的前两次读取仍会立即开始。
  现在租户可以进行更多读取，最多可占用 pod 除一个之外的全部读取槽位，但每次额外读取只有在覆盖至少三个不同设备，
  或其最早的检查已等待 2 毫秒时才会开始，并且仅在数据库的响应速度与近期大致相当时进行；一旦读取变慢，
  租户就只进行前两次读取，与以前相同。在连接池较小的 pod 上，单个繁忙租户不再能占用全部读取槽位；
  释放的槽位会交给正在进行的读取最少的等待租户，因此任何租户都不会被无限期跳过。两个新指标描述这些读取：
  按 `reason`（`first`、`devices`、`waited`、`draining`）统计的 `resolve_token_reads_started_total`，
  以及每次读取设备数的直方图 `resolve_token_read_devices`。保证不变：每次检查都由在该检查发起之后才开始的读取来回答。
  无需修改任何设置。
