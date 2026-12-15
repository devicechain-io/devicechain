---
section: whats-new
---

## en

- **An agent kill that cannot be applied keeps every command-delivery replica fenced.** When
  command-delivery cannot apply a tenant's agent kill, the replica that received it now holds the
  kill and keeps retrying, instead of giving it up after a fixed number of deliveries. While it is
  held, no replica dispatches agent-proposed commands; ordinary commands are unaffected. If that
  replica stops, another one takes the kill over. Previously, once the deliveries ran out, only the
  replica that received the last one stayed fenced, and the others could dispatch an agent command
  the kill should have cancelled. During the upgrade, replicas still on the previous version keep
  the previous behavior.

## es

- **Un kill de agente que no se puede aplicar mantiene bloqueadas todas las réplicas de
  command-delivery.** Cuando command-delivery no puede aplicar el kill de agente de un tenant, la
  réplica que lo recibió ahora lo retiene y sigue reintentando, en lugar de abandonarlo tras un
  número fijo de entregas. Mientras está retenido, ninguna réplica despacha comandos propuestos por
  agentes; los comandos ordinarios no se ven afectados. Si esa réplica se detiene, otra se hace
  cargo del kill. Antes, una vez agotadas las entregas, solo la réplica que recibió la última
  quedaba bloqueada, y las demás podían despachar un comando de agente que el kill debía haber
  cancelado. Durante la actualización, las réplicas que aún ejecutan la versión anterior mantienen
  el comportamiento anterior.

## zh-CN

- **无法应用的代理终止指令会让所有 command-delivery 副本保持隔离。** 当 command-delivery 无法应用
  某个租户的代理终止指令时，收到该指令的副本现在会持有它并持续重试，而不是在固定次数的投递后放弃。
  在其被持有期间，任何副本都不会派发由代理提议的命令；普通命令不受影响。如果该副本停止，另一个副本会
  接管该终止指令。此前，投递次数用尽后，只有收到最后一次投递的副本保持隔离，其他副本可能派发本应被该
  终止指令取消的代理命令。升级期间，仍运行旧版本的副本保持旧行为。
