---
section: whats-new
---

## en

- A platform operator can now decide about command sends that can never be confirmed because the command delivery process that made them is gone. The admin API lists these processes with `blockedCommandPublishers` and records the decision with `assumeCommandPublisherSends`. The sends then count as assumed delivered, and they are never sent again. The operator, reason and time are kept for good. This applies only to builds that enforce control claims. Enforcement is still disabled in this release, so both operations are refused.

## es

- Un operador de la plataforma ya puede decidir sobre los envíos de comandos que nunca se podrán confirmar porque ya no existe el proceso de entrega de comandos que los hizo. La API de administración muestra estos procesos con `blockedCommandPublishers` y registra la decisión con `assumeCommandPublisherSends`. A partir de ahí, esos envíos se dan por entregados y no se repiten nunca. El operador, el motivo y la hora se conservan de forma permanente. Esto solo se aplica a las compilaciones que hacen cumplir las reservas de control. En esta versión su aplicación sigue desactivada, por lo que ambas operaciones se rechazan.

## zh-CN

- 如果发出命令的命令投递进程已不存在，相应的发送就永远无法得到确认。平台运维人员现在可以对这类发送作出决定。管理 API 通过 `blockedCommandPublishers` 列出这些进程，并通过 `assumeCommandPublisherSends` 记录决定。此后，这些发送会被视为已送达，并且绝不会重新发送。运维人员、原因和时间会永久保留。此功能仅适用于强制执行控制声明的构建。本版本仍未启用强制执行，因此这两个操作都会被拒绝。
