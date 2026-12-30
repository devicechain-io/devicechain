---
section: whats-new
---

## en

- **An acting intent stops when its guide says it does (Preview, off by default).** Every minute, the platform now asks again whether the person who started the intent still holds all three permissions that starting it needs, and whether the intent's owner still qualifies. If either does not, the intent stops. If there is no answer, the approval is not renewed. An intent also stops when its group grows past the approved ceiling, and its bulk changes are never closer together than `reconcile.minIntervalSeconds` of the approved spec. A stopped intent needs a new review. See [What limits it](../guides/intents.md#acting-intents-limits).

## es

- **Una intención que actúa se detiene cuando su guía lo dice (versión preliminar, desactivada de forma predeterminada).** Cada minuto, la plataforma vuelve a preguntar si la persona que inició la intención conserva los tres permisos necesarios para iniciarla, y si el propietario de la intención sigue cumpliendo los requisitos. Si alguno no los cumple, la intención se detiene. Si no hay respuesta, la aprobación no se renueva. Una intención también se detiene cuando su grupo supera el límite aprobado, y entre sus cambios masivos nunca pasa menos tiempo que el `reconcile.minIntervalSeconds` de la especificación aprobada. Una intención detenida necesita una nueva revisión. Consulta [Qué la limita](../guides/intents.md#acting-intents-limits).

## zh-CN

- **执行中的意图会按指南所述停止（预览，默认关闭）。** 平台现在每分钟都会重新询问：启动意图的人员是否仍拥有启动所需的全部三项权限，以及意图的所有者是否仍符合条件。任何一方不再符合，意图就会停止。如果没有得到答复，则不会续期批准。当设备组超过已批准的上限时，意图也会停止；其批量变更之间的间隔绝不会短于已批准规格中的 `reconcile.minIntervalSeconds`。已停止的意图需要重新审核。参见[执行限制](../guides/intents.md#acting-intents-limits)。
