---
section: whats-new
---

## en

- **Command-delivery retries failed agent kills across replicas.** The receiving replica stops
  dispatching agent-proposed commands immediately. Other upgraded replicas stop on their next
  successful backlog check, normally within a second. A failed check or a previous-version replica
  can leave an earlier idle vote valid for up to 30 seconds. Ordinary commands are unaffected.
  Upgraded replicas record each kill before applying it and check that shared record before
  resuming. They can recover a recorded kill even if the original message expires after seven days
  or is evicted at the 1 MiB limit. Previous-version replicas do not read the record: if a kill is
  evicted before it applies, they can resume agent dispatch, so finish the upgrade before relying
  on this recovery. Until the broker provisions this store, upgraded replicas refuse agent dispatch.
  If recording fails, takeover requires a retained message with deliveries left. Repeat the kill
  if the message is lost, the last holder stops, or an old replica gives up on the final delivery.

## es

- **Command-delivery reintenta las órdenes de detención de agentes fallidas entre réplicas.**
  La réplica receptora deja de enviar de inmediato los comandos propuestos por agentes. Las demás
  réplicas actualizadas se detienen en la siguiente consulta correcta de entregas pendientes,
  normalmente en un segundo. Si la consulta falla o la réplica usa la versión anterior, la última
  confirmación puede seguir siendo válida hasta 30 segundos. Los comandos ordinarios no cambian.
  Antes de reanudar los envíos, las réplicas actualizadas consultan un registro compartido de órdenes.
  Cada orden queda registrada antes de aplicarse, y se puede recuperar aunque el mensaje caduque a
  los siete días o se descarte al alcanzar 1 MiB. Las réplicas de la versión anterior no consultan
  ese registro: si una orden se descarta antes de aplicarse, pueden reanudar los envíos de agentes.
  Complete la actualización antes de depender de esta recuperación. Hasta que el bróker cree el registro, rechazan los envíos de agentes. Si el registro
  falla, otra réplica solo puede recuperar un mensaje conservado con entregas disponibles. Repita la
  orden si se pierde el mensaje, se detiene la réplica que retiene la última entrega o una réplica
  anterior abandona esa entrega.

## zh-CN

- **command-delivery 支持跨副本重试失败的代理终止指令。** 收到指令的副本会立即停止派发代理提议的命令。
  其他已升级的副本会在下次成功检查待处理消息时停止派发，通常在一秒内。若检查失败或副本仍在运行旧版本，
  上次确认无积压的结果最多可继续生效 30 秒。普通命令不受影响。已升级的副本在恢复派发前还会检查共享的
  记录；每条指令在应用前即会写入该记录。即使原消息在七天后过期或因达到 1 MiB 上限而被移除，仍可恢复
  已记录的指令。旧版本副本不读取该记录：如果指令在应用前被移除，它们可能恢复派发代理命令，因此请先完成
  升级，再依赖这一恢复机制。
  在消息代理创建该存储之前，已升级的副本会拒绝派发代理命令。若记录失败，只有消息仍保留且还有投递次数时，
  其他副本才能接管。如果消息丢失、持有最后一次投递的副本停止运行，或旧版本副本放弃最后一次投递，请重新发出终止指令。
