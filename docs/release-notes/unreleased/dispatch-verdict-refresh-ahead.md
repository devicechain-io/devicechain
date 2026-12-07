---
section: whats-new
---

## en

- **A standing hold is recorded as a refusal at every dispatch.** Command delivery now refreshes each queued command's claim verdict before it lapses, instead of shortly after. Previously a command dispatched in that gap was journalled `WOULD_DEFER` / `VERDICT_EXPIRED` even though the hold was still in force. The refresh reads claim evidence from device management about once a second per queued command of a tenant that has had a hold, where it used to be about once every two seconds.

## es

- **Una retención vigente se registra como rechazo en cada despacho.** La entrega de comandos ahora renueva el veredicto de reclamación de cada comando en cola antes de que caduque, en lugar de poco después. Antes, un comando despachado en ese intervalo se registraba como `WOULD_DEFER` / `VERDICT_EXPIRED` aunque la retención siguiera vigente. La renovación consulta la evidencia de reclamación en la gestión de dispositivos aproximadamente una vez por segundo por cada comando en cola de un inquilino que ha tenido una retención, donde antes era aproximadamente una vez cada dos segundos.

## zh-CN

- **仍然有效的保持在每次派发时都记录为拒绝。** 命令投递现在会在每条排队命令的声明裁决过期之前刷新它，而不是在过期后不久才刷新。此前，在这段间隙中派发的命令会被记录为 `WOULD_DEFER` / `VERDICT_EXPIRED`，尽管保持仍然有效。对于曾经设置过保持的租户，刷新会针对每条排队命令大约每秒从设备管理读取一次声明证据，而以前大约每两秒一次。
