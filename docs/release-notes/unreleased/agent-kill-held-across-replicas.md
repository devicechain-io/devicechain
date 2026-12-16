---
section: whats-new
---

## en

- **A failed agent kill no longer lets other command-delivery replicas resume agent commands
  while it is being retried.** When command-delivery cannot apply a tenant's agent kill, the
  replica that received it now holds the kill and keeps retrying, instead of letting it run out of
  deliveries. While it is held, every replica stops dispatching agent-proposed commands within
  about a second; ordinary commands are unaffected. If the holding replica stops, another takes
  the kill over. This narrows, but does not close, the case where a kill is lost: a kill can still
  be given up if the replica holding its last delivery stops, or if a replica still on the
  previous version receives its last delivery during an upgrade.

## es

- **Un kill de agente fallido ya no permite que otras réplicas de command-delivery reanuden los
  comandos de agente mientras se reintenta.** Cuando command-delivery no puede aplicar el kill de
  agente de un tenant, la réplica que lo recibió ahora lo retiene y sigue reintentando, en lugar
  de dejar que se agoten sus entregas. Mientras está retenido, todas las réplicas dejan de
  despachar comandos propuestos por agentes en aproximadamente un segundo; los comandos ordinarios
  no se ven afectados. Si la réplica que lo retiene se detiene, otra se hace cargo del kill. Esto
  reduce, pero no elimina, el caso en que se pierde un kill: un kill aún puede abandonarse si se
  detiene la réplica que retiene su última entrega, o si una réplica que todavía ejecuta la versión
  anterior recibe su última entrega durante una actualización.

## zh-CN

- **失败的代理终止指令在重试期间不再允许其他 command-delivery 副本恢复代理命令。** 当
  command-delivery 无法应用某个租户的代理终止指令时，收到该指令的副本现在会持有它并持续重试，而不是
  任其耗尽投递次数。在其被持有期间，所有副本会在约一秒内停止派发由代理提议的命令；普通命令不受影响。
  如果持有该指令的副本停止，另一个副本会接管。这缩小了但并未消除终止指令丢失的情形：如果持有其最后
  一次投递的副本停止，或在升级期间仍运行旧版本的副本收到其最后一次投递，该终止指令仍可能被放弃。
