---
section: whats-new
---

## en

- **An intent's status is served (Preview).** `Intent.status` on the automation GraphQL API reports what a published intent would be if it acted: a state (`SATISFIED`, `CONVERGING`, `PARTIAL` or `BLOCKED`), a code that says why when there is one, whether the latest evaluation could read what it needed, whether the intent's owner still qualifies, and the evaluation it rests on (`plan`, null until one has been recorded): the number of devices in the target, how many hold the intended value, how many do not, how many cannot take it, how many a bulk change would carry, and how many joined or left the target. It needs `intent:read`. Nothing is changed on a device in this release.
  - **Every count is from the desired record:** the configuration DeviceChain holds for each device, not what the device has reported. A drifted count of 0 means the record matches the intent, not that devices applied it.
  - **`status` is null when there is nothing to report,** and null never means satisfied. An intent has no status while it is a draft, suspended or retired, and from the moment it is published, rolled back or resumed until the first evaluation after that has completed.
  - **A first evaluation that cannot read the target is reported, not hidden.** If device-management cannot be reached when an intent is first evaluated after being published, rolled back or resumed, the status is `BLOCKED` with the code `DEPENDENCY_UNAVAILABLE` and `plan` is null, because no evaluation has been recorded yet. `plan` is also null for the other statuses that are known before anything is recorded: `OBSERVATION_UNSTABLE`, `NOT_ACTIVATED`, `OWNER_NOT_QUALIFIED` and `OWNER_STANDING_UNKNOWN`.
  - **Recorded evaluations are pruned.** Once an hour each automation pod deletes an intent's recorded evaluations beyond its newest 5,000 and those older than 90 days. The evaluation an intent's status rests on is never deleted, so an intent that has not changed for longer than that keeps its status. `devicechain_automation_intent_plans_pruned_total` counts the deletions.
  - **A count is null when it was not measured.** When the target was refused, or had more devices than the intent's ceiling, no device was read: the counts by outcome are null, never 0.
  - A refused target is reported by its code alone. `effectiveIntervalSeconds` is set when a slow intent is being evaluated less often than it asked.

## es

- **Se ofrece el estado de una intención (vista previa).** `Intent.status`, en la API GraphQL de automatización, informa de lo que sería una intención publicada si actuara: un estado (`SATISFIED`, `CONVERGING`, `PARTIAL` o `BLOCKED`), un código que indica el motivo cuando lo hay, si la última evaluación pudo leer lo que necesitaba, si el propietario de la intención sigue cumpliendo los requisitos y la evaluación en la que se basa (`plan`, nulo hasta que se haya registrado una): el número de dispositivos del destino, cuántos tienen el valor previsto, cuántos no, cuántos no pueden tomarlo, cuántos incluiría un cambio masivo y cuántos entraron en el destino o salieron de él. Requiere `intent:read`. En esta versión no se cambia nada en ningún dispositivo.
  - **Todos los recuentos proceden del registro deseado:** la configuración que DeviceChain conserva para cada dispositivo, no lo que el dispositivo ha informado. Un recuento de desviados igual a 0 significa que el registro coincide con la intención, no que los dispositivos la hayan aplicado.
  - **`status` es nulo cuando no hay nada de lo que informar,** y nulo nunca significa satisfecha. Una intención no tiene estado mientras es un borrador, está suspendida o retirada, ni desde el momento en que se publica, se revierte o se reanuda hasta que se ha completado la primera evaluación posterior.
  - **Una primera evaluación que no puede leer el destino se comunica, no se oculta.** Si no se puede contactar con device-management cuando una intención se evalúa por primera vez tras publicarse, revertirse o reanudarse, el estado es `BLOCKED` con el código `DEPENDENCY_UNAVAILABLE` y `plan` es nulo, porque todavía no se ha registrado ninguna evaluación. `plan` también es nulo en los demás estados que se conocen antes de registrar nada: `OBSERVATION_UNSTABLE`, `NOT_ACTIVATED`, `OWNER_NOT_QUALIFIED` y `OWNER_STANDING_UNKNOWN`.
  - **Las evaluaciones registradas se purgan.** Una vez por hora, cada pod de automatización elimina las evaluaciones registradas de una intención que quedan más allá de las 5000 más recientes y las que tienen más de 90 días. La evaluación en la que se basa el estado de una intención nunca se elimina, de modo que una intención que no ha cambiado en más tiempo conserva su estado. `devicechain_automation_intent_plans_pruned_total` cuenta las eliminaciones.
  - **Un recuento es nulo cuando no se ha medido.** Cuando el destino fue rechazado, o tenía más dispositivos que el límite de la intención, no se leyó ningún dispositivo: los recuentos por resultado son nulos, nunca 0.
  - Un destino rechazado se comunica únicamente con su código. `effectiveIntervalSeconds` se establece cuando una intención lenta se está evaluando con menos frecuencia de la que pidió.

## zh-CN

- **现在提供意图的状态（预览）。** 自动化 GraphQL API 上的 `Intent.status` 报告已发布的意图如果执行操作将处于什么状态：一个状态（`SATISFIED`、`CONVERGING`、`PARTIAL` 或 `BLOCKED`）、在有原因时说明原因的代码、最近一次评估是否读到了所需的内容、意图的所有者是否仍符合条件，以及该状态所依据的评估（`plan`，在记录第一次评估之前为 null）：目标中的设备数量、其中有多少持有预期值、有多少没有、有多少无法接受该值、一次批量变更会包含多少台，以及有多少台加入或离开了目标。读取它需要 `intent:read`。在此版本中不会更改任何设备上的内容。
  - **所有计数都来自期望记录：** 即 DeviceChain 为每台设备保存的配置，而非设备上报的内容。偏离计数为 0 表示记录与意图一致，并不表示设备已经应用了它。
  - **没有可报告的内容时，`status` 为 null，** 而 null 绝不表示已满足。意图在草稿、已暂停或已退役期间没有状态；从发布、回滚或恢复的那一刻起，直到此后的第一次评估完成之前，也没有状态。
  - **无法读取目标的首次评估会被报告，而不是被隐藏。** 如果意图在发布、回滚或恢复后首次评估时无法访问 device-management，状态为 `BLOCKED`，代码为 `DEPENDENCY_UNAVAILABLE`，并且 `plan` 为 null，因为尚未记录任何评估。对于在记录任何内容之前就已知的其他状态，`plan` 同样为 null：`OBSERVATION_UNSTABLE`、`NOT_ACTIVATED`、`OWNER_NOT_QUALIFIED` 和 `OWNER_STANDING_UNKNOWN`。
  - **已记录的评估会被清理。** 每个自动化 Pod 每小时删除一次意图的已记录评估中超出最新 5,000 条的部分以及超过 90 天的部分。意图状态所依据的那次评估永远不会被删除，因此长时间没有变化的意图仍保留其状态。`devicechain_automation_intent_plans_pruned_total` 统计删除的数量。
  - **未测量的计数为 null。** 当目标被拒绝，或其设备数量超过意图的上限时，不会读取任何设备：按结果统计的计数为 null，而不是 0。
  - 被拒绝的目标仅以其代码报告。当较慢的意图被评估的频率低于其要求时，会设置 `effectiveIntervalSeconds`。
