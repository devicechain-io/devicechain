---
section: whats-new
---

## en

- **Command control evidence.** When device-management keeps timing out on one kind of command, command-delivery now still refreshes the control verdicts of the tenant's other kinds of queued command. Before, with a shard holding exactly one page of active commands (64), or with more than one shard, the same stalled question could be asked first on every pass, so the other questions were never asked and their recorded control evidence (the shadow verdicts that activation readiness reads) lapsed.

## es

- **Evidencia de control de comandos.** Cuando device-management agota el tiempo de espera una y otra vez con un tipo de comando, command-delivery sigue actualizando los veredictos de control de los demás tipos de comando en cola del inquilino. Antes, con un shard que tenía exactamente una página de comandos activos (64), o con más de un shard, la misma pregunta bloqueada podía hacerse primero en cada pasada, de modo que las demás preguntas nunca se hacían y su evidencia de control registrada (los veredictos en modo sombra que lee la preparación para la activación) caducaba.

## zh-CN

- **命令控制证据。** 当 device-management 对某一类命令反复超时时，command-delivery 现在仍会刷新该租户其他类型排队命令的控制裁决。此前，当某个分片恰好有一页活动命令（64 条）或存在多个分片时，同一个卡住的问题可能在每一轮都被最先询问，导致其他问题始终未被询问，其记录的控制证据（激活就绪检查读取的影子裁决）随之过期。
