---
section: whats-new
---

## en

- **More token checks per tenant at once.** Before resolving an event, device-management confirms
  that the sending device still holds its token. Each pod ran at most one such database read per
  tenant at a time, so under load a busy tenant's events queued behind that read. A pod now runs
  as many of these reads at once as it has resolvers, capped by what its database connection pool
  holds after keeping four connections for other work. One tenant may use all of them but one,
  so a busy tenant leaves a slot for another tenant's events; a pod whose cap is a single read has
  no slot to keep, and its tenants take that read in turn. When several busy tenants fill the pod,
  a freed read goes first to the tenant running the fewest, and no waiting tenant is passed over
  more than a few times, even while one of its reads is stuck. The total never exceeds that pod-wide cap, so the reads draw no more database
  connections than before. The cost is more database statements per event, because fewer checks
  share each read. The guarantee is unchanged: every check is answered by a read that started
  after the check was made, so an event from a deleted or retokened device is still refused, and a
  read that fails or times out never confirms a token. There is no setting to change.

## es

- **Más comprobaciones de token por inquilino a la vez.** Antes de resolver un evento,
  device-management confirma que el dispositivo emisor aún posee su token. Cada pod ejecutaba como
  máximo una de esas lecturas de base de datos por inquilino a la vez, de modo que, bajo carga, los
  eventos de un inquilino activo esperaban en cola detrás de esa lectura. Ahora un pod ejecuta a la
  vez tantas de estas lecturas como resolvedores tiene, limitadas por lo que cabe en su pool de
  conexiones a la base de datos tras reservar cuatro conexiones para otras tareas. Un solo
  inquilino puede usarlas todas menos una, de modo que un inquilino activo deja una plaza para los
  eventos de otro; un pod cuyo límite es una sola lectura no tiene plaza que reservar, y sus
  inquilinos usan esa lectura por turnos. Cuando varios inquilinos activos llenan el pod, una
  lectura liberada pasa primero al inquilino que menos ejecuta, y ningún inquilino en espera es
  adelantado más de unas pocas veces, aunque una de sus lecturas esté bloqueada. El total nunca supera
  ese límite del pod, por lo que las lecturas no usan más conexiones a la base de datos que antes.
  El coste es más sentencias de base de datos por evento, porque menos comprobaciones comparten
  cada lectura. La garantía no cambia: cada comprobación se responde con una lectura que empezó
  después de hacerse la comprobación, por lo que un evento de un dispositivo eliminado o con un
  token nuevo se sigue rechazando, y una lectura que falla o agota su tiempo nunca confirma un
  token. No hay ningún ajuste que cambiar.

## zh-CN

- **每个租户可同时进行更多令牌检查。** 在解析事件之前，device-management 会确认发送设备仍持有其令牌。
  过去每个 pod 对每个租户同一时间最多只执行一次这样的数据库读取，因此在负载下，繁忙租户的事件会排队等待该读取。
  现在每个 pod 可同时执行的此类读取数量与其解析器数量相同，并受限于其数据库连接池在为其他工作保留四个连接后的剩余数量；
  单个租户最多可以使用其中除一个以外的全部读取，因此繁忙租户会为其他租户的事件留出一个名额；
  若某个 pod 的上限只有一次读取，则没有可保留的名额，其各租户轮流使用这一次读取。
  当多个繁忙租户占满该 pod 时，释放出的读取会优先分配给当前执行读取最少的租户，
  且任何等待中的租户被跳过的次数都不会超过几次，即使它的某次读取卡住也是如此。读取总数从不超过该 pod 级上限，
  因此这些读取占用的数据库连接不会比以前更多。代价是每个事件的数据库语句更多，因为共享同一次读取的检查变少了。
  保证不变：每次检查都由在该检查发起之后才开始的读取来回答，因此来自已删除或已更换令牌的设备的事件仍会被拒绝，
  而失败或超时的读取永远不会确认令牌。无需修改任何设置。
