---
section: whats-new
---

## en

- A platform operator can now decide about command sends that can never be confirmed because the command delivery process that made them is gone. The admin API lists these processes with `blockedCommandPublishers` and records the decision with `assumeCommandPublisherSends`. The sends then count as assumed delivered, and they are never sent again. The operator, reason and time are kept for good. Such a process blocks claims enforcement for every tenant until it is decided.

## es

- Un operador de la plataforma ya puede decidir sobre los envíos de comandos que nunca se podrán confirmar porque ya no existe el proceso de entrega de comandos que los hizo. La API de administración muestra estos procesos con `blockedCommandPublishers` y registra la decisión con `assumeCommandPublisherSends`. A partir de ahí, esos envíos se dan por entregados y no se repiten nunca. El operador, el motivo y la hora se conservan de forma permanente. Mientras no se decide, ese proceso impide aplicar las retenciones de control en todos los inquilinos.

## zh-CN

- 如果发出命令的命令投递进程已不存在，相应的发送就永远无法得到确认。平台运维人员现在可以对这类发送作出决定。管理 API 通过 `blockedCommandPublishers` 列出这些进程，并通过 `assumeCommandPublisherSends` 记录决定。此后，这些发送会被视为已送达，并且绝不会重新发送。运维人员、原因和时间会永久保留。在作出决定之前，这样的进程会阻止所有租户强制执行控制保持。
