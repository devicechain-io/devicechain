---
section: whats-new
---

## en

- **Control holds: each command records what admission would have said.** Command delivery now asks device-management's `controlAdmission` about every command it creates (a single command, each device of a batch or a retried batch, each command of a campaign cycle, and the command of an approved agent proposal) and keeps the answer with the command: `ADMITTED`, `MANUAL_OVER_HOLD`, or the refusal code a later release would give (`CONTROL_HOLD`, `CONTROL_CLAIM`), with the claim generation it was judged at. See [control holds](../guides/control-holds.md#command-evidence).
  - **Nothing acts on it.** A command whose recorded answer is a refusal code is enqueued, dispatched and delivered exactly like any other. No hold stops, delays or cancels a command in this release.
  - When the question cannot be answered, the command is created as usual and keeps nothing. That includes a device-management server of the earlier release during the rolling upgrade, which does not serve the query. An unanswered question is never recorded as admitted. The read waits at most one second per question and five seconds for a whole batch.
  - The record is not yet a field of the GraphQL API. `control_evidence_devices_total{path,outcome}` counts the devices asked about, by path (`single`, `batch`, `retry`, `campaign`, `proposal`) and outcome (`recorded`, `unavailable`, `not_found`, `shortcircuit`).
  - A tenant that holds no claim is not asked about for every command. After an answer shows claim generation `0`, each command-delivery server records `ADMITTED` at generation `0` for that tenant's validated devices for two seconds without asking (`shortcircuit`). The first claim a tenant ever places can therefore be missing from the record of commands created in the two seconds after it, so read counts taken from the record as approximate at that edge. A tenant that holds any claim is asked about for every command.
  - Commands created before the upgrade, or by a command-delivery server of the earlier release while the upgrade rolls out, keep nothing.

## es

- **Retenciones de control: cada comando registra lo que habría dicho la admisión.** La entrega de comandos pregunta ahora a `controlAdmission` de device-management por cada comando que crea (un comando individual, cada dispositivo de un lote o de un lote reintentado, cada comando de un ciclo de campaña y el comando de una propuesta de agente aprobada) y guarda la respuesta junto al comando: `ADMITTED`, `MANUAL_OVER_HOLD` o el código de rechazo que daría una versión posterior (`CONTROL_HOLD`, `CONTROL_CLAIM`), con la generación de reclamaciones con la que se evaluó. Consulta [retenciones de control](../guides/control-holds.md#command-evidence).
  - **Nada actúa en función de ello.** Un comando cuya respuesta registrada es un código de rechazo se encola, se despacha y se entrega exactamente igual que cualquier otro. En esta versión ninguna retención detiene, retrasa ni cancela un comando.
  - Cuando la pregunta no se puede responder, el comando se crea como siempre y no guarda nada. Eso incluye un servidor de device-management de la versión anterior durante la actualización gradual, que no ofrece la consulta. Una pregunta sin respuesta nunca se registra como admitida. La lectura espera como máximo un segundo por pregunta y cinco segundos para un lote entero.
  - El registro todavía no es un campo de la API de GraphQL. `control_evidence_devices_total{path,outcome}` cuenta los dispositivos por los que se preguntó, por vía (`single`, `batch`, `retry`, `campaign`, `proposal`) y resultado (`recorded`, `unavailable`, `not_found`, `shortcircuit`).
  - Por un inquilino que no tiene ninguna reclamación no se pregunta en cada comando. Después de que una respuesta muestre la generación de reclamaciones `0`, cada servidor de entrega de comandos registra `ADMITTED` con generación `0` para los dispositivos validados de ese inquilino durante dos segundos sin preguntar (`shortcircuit`). Por eso la primera reclamación que un inquilino llega a crear puede faltar en el registro de los comandos creados en los dos segundos siguientes; lee los recuentos obtenidos del registro como aproximados en ese borde. Por un inquilino que tiene alguna reclamación se pregunta en cada comando.
  - Los comandos creados antes de la actualización, o por un servidor de entrega de comandos de la versión anterior mientras se despliega la actualización, no guardan nada.

## zh-CN

- **控制保持：每条命令都会记录准入本应给出的结论。** 命令投递现在会就它创建的每条命令（单条命令、批次或重试批次中的每台设备、活动周期中的每条命令，以及已批准的智能体提案所对应的命令）询问 device-management 的 `controlAdmission`，并把回答与命令保存在一起：`ADMITTED`、`MANUAL_OVER_HOLD`，或后续版本将给出的拒绝代码（`CONTROL_HOLD`、`CONTROL_CLAIM`），以及评估时所依据的声明代数。参见[控制保持](../guides/control-holds.md#command-evidence)。
  - **没有任何功能依据它采取行动。** 记录的回答为拒绝代码的命令，其入队、下发和送达与其他命令完全相同。在此版本中，任何保持都不会阻止、延迟或取消命令。
  - 当问题无法得到回答时，命令照常创建且不保存任何内容。这包括滚动升级期间旧版本的 device-management 服务器，它不提供该查询。未得到回答的问题绝不会被记录为已准入。读取每次询问最多等待一秒，整个批次最多五秒。
  - 该记录目前还不是 GraphQL API 的字段。`control_evidence_devices_total{path,outcome}` 按路径（`single`、`batch`、`retry`、`campaign`、`proposal`）和结果（`recorded`、`unavailable`、`not_found`、`shortcircuit`）统计被询问的设备数。
  - 对于没有任何声明的租户，不会对每条命令都询问。在某个回答显示声明代数为 `0` 之后，每台命令投递服务器会在两秒内不经询问，直接为该租户已验证的设备记录 `ADMITTED` 和代数 `0`（`shortcircuit`）。因此，租户有史以来的第一个声明可能不会体现在其后两秒内创建的命令的记录中；在这一边界上，由该记录得出的计数应视为近似值。只要租户持有任何声明，每条命令都会询问。
  - 升级前创建的命令，或在升级滚动期间由旧版本的命令投递服务器创建的命令，不保存任何内容。
