---
section: whats-new
---

## en

- **Control holds record command evidence (Preview).** Command delivery records what device-management's `controlAdmission` would have said about single commands, batches and their retries, campaign cycles, and commands from approved agent proposals. The evidence includes `ADMITTED`, `MANUAL_OVER_HOLD`, or the refusal code a later release would give (`CONTROL_HOLD`, `CONTROL_CLAIM`), along with the claim generation used to judge the command. See [control holds](../guides/control-holds.md#command-evidence).
  - **Nothing acts on it.** A command whose recorded answer is a refusal code is enqueued, dispatched and delivered exactly like any other. No hold stops, delays or cancels a command in this release.
  - When the question cannot be answered, the command is created as usual and keeps nothing. That includes a device-management server of the earlier release during the rolling upgrade, which does not serve the query. An unanswered question is never recorded as admitted. The read waits at most one second per question and five seconds for a whole batch.
  - The record is not yet a field of the GraphQL API. `control_evidence_devices_total{path,outcome}` counts the devices asked about, by path (`single`, `batch`, `retry`, `campaign`, `proposal`) and outcome (`recorded`, `unavailable`, `not_found`, `shortcircuit`).
  - After an answer shows that a tenant has never held a claim (generation `0`), each command-delivery server records `ADMITTED` at generation `0` for that tenant's validated devices for two seconds without asking (`shortcircuit`). The first claim a tenant ever places can therefore be missing from the record of commands created in the two seconds after it, so read counts taken from the record as approximate at that edge.
  - With a live hold, a single command normally makes one evidence request and a batch makes one per chunk of up to 500 distinct devices. Each request added a few milliseconds in the enqueue benchmark. For tenants that have never held a claim, the benchmark allows up to 1 ms of added latency at p99 for single commands and up to 5% at p50 for batches. Batch p99 and the separate results for tenants with live holds are informational.
  - Commands created before the upgrade, or by a command-delivery server of the earlier release while the upgrade rolls out, keep nothing.

## es

- **Las retenciones de control registran evidencia de comandos (vista previa).** La entrega de comandos registra lo que habría respondido `controlAdmission` de device-management para los comandos individuales, los lotes y sus reintentos, los ciclos de campaña y los comandos de propuestas de agente aprobadas. La evidencia incluye `ADMITTED`, `MANUAL_OVER_HOLD` o el código de rechazo que daría una versión posterior (`CONTROL_HOLD`, `CONTROL_CLAIM`), junto con la generación de reclamaciones usada para evaluar el comando. Consulta [retenciones de control](../guides/control-holds.md#command-evidence).
  - **Nada actúa en función de ello.** Un comando cuya respuesta registrada es un código de rechazo se encola, se despacha y se entrega exactamente igual que cualquier otro. En esta versión ninguna retención detiene, retrasa ni cancela un comando.
  - Cuando la pregunta no se puede responder, el comando se crea como siempre y no guarda nada. Eso incluye un servidor de device-management de la versión anterior durante la actualización gradual, que no ofrece la consulta. Una pregunta sin respuesta nunca se registra como admitida. La lectura espera como máximo un segundo por pregunta y cinco segundos para un lote entero.
  - El registro todavía no es un campo de la API de GraphQL. `control_evidence_devices_total{path,outcome}` cuenta los dispositivos por los que se preguntó, por vía (`single`, `batch`, `retry`, `campaign`, `proposal`) y resultado (`recorded`, `unavailable`, `not_found`, `shortcircuit`).
  - Cuando una respuesta muestra que un inquilino nunca ha tenido una reclamación (generación `0`), cada servidor de entrega de comandos registra `ADMITTED` con generación `0` para sus dispositivos validados durante dos segundos sin preguntar (`shortcircuit`). Por eso la primera reclamación del inquilino puede faltar en el registro de los comandos creados en los dos segundos siguientes. Los recuentos del registro son aproximados en ese intervalo.
  - Con una retención activa, un comando individual suele hacer una solicitud de evidencia y un lote hace una por cada bloque de hasta 500 dispositivos distintos. Cada solicitud añadió unos milisegundos en la prueba de rendimiento de encolado. Para los inquilinos que nunca han tenido una reclamación, la prueba admite hasta 1 ms de latencia adicional en el p99 de los comandos individuales y hasta un 5 % en el p50 de los lotes. El p99 de los lotes y los resultados separados para inquilinos con retenciones activas son informativos.
  - Los comandos creados antes de la actualización, o por un servidor de entrega de comandos de la versión anterior mientras se despliega la actualización, no guardan nada.

## zh-CN

- **控制保持会记录命令证据（预览）。** 命令投递会记录 device-management 的 `controlAdmission` 对单条命令、批次及其重试、活动周期以及已批准的智能体提案中的命令本应给出的结论。证据包括 `ADMITTED`、`MANUAL_OVER_HOLD` 或后续版本将给出的拒绝代码（`CONTROL_HOLD`、`CONTROL_CLAIM`），以及评估命令时所依据的声明代数。参见[控制保持](../guides/control-holds.md#command-evidence)。
  - **没有任何功能依据它采取行动。** 记录的回答为拒绝代码的命令，其入队、下发和送达与其他命令完全相同。在此版本中，任何保持都不会阻止、延迟或取消命令。
  - 当问题无法得到回答时，命令照常创建且不保存任何内容。这包括滚动升级期间旧版本的 device-management 服务器，它不提供该查询。未得到回答的问题绝不会被记录为已准入。读取每次询问最多等待一秒，整个批次最多五秒。
  - 该记录目前还不是 GraphQL API 的字段。`control_evidence_devices_total{path,outcome}` 按路径（`single`、`batch`、`retry`、`campaign`、`proposal`）和结果（`recorded`、`unavailable`、`not_found`、`shortcircuit`）统计被询问的设备数。
  - 如果回答显示租户从未持有过声明（代数为 `0`），每台命令投递服务器会在两秒内不经询问，直接为该租户已验证的设备记录 `ADMITTED` 和代数 `0`（`shortcircuit`）。因此，租户首个声明可能不会体现在其后两秒内创建的命令记录中。该时间段的记录计数是近似值。
  - 对于有有效保持的租户，通常每条单独的命令发送一次证据请求，批次中每组最多 500 台不同的设备发送一次请求。在入队基准测试中，每次请求增加了几毫秒的延迟。对于从未持有过声明的租户，测试允许单条命令的 p99 延迟最多增加 1 毫秒，批次的 p50 延迟最多增加 5%。批次的 p99 和有有效保持的租户的单独测试结果仅供参考。
  - 升级前创建的命令，或在升级滚动期间由旧版本的命令投递服务器创建的命令，不保存任何内容。
