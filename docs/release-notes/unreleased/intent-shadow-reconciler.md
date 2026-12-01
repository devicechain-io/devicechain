---
section: whats-new
---

## en

- **The automation area evaluates published intents (Preview).** Every 15 seconds each automation pod claims the published intents that are due and evaluates each one, at most two at a time per pod. An evaluation only reads device-management (the members of the target group and what they hold, whether the intent's owner still qualifies, and whether a bulk change could start in the tenant) and records what the intent would do in the automation area's own database. No intent acts on a device in this release.
  - **A pod that does not hold the broker boundary evaluates nothing.** While it cannot show that the broker refuses an anonymous client, every pass is skipped: it claims no intent and asks device-management nothing. Evaluation resumes by itself.
  - **During an upgrade from v1.10**, an evaluation that reaches a device-management pod of the earlier release records nothing and is tried again later.
  - **New metrics.** `devicechain_automation_intent_evaluations_total{outcome,code}` counts every evaluation by how it ended, and `devicechain_automation_intent_reconciler_passes_total{outcome}` counts the passes (`skipped` is a pass on a pod that does not hold the boundary). `devicechain_automation_intent_seam_calls_total` now also counts the calls evaluations make, under the operations `page`, `preview`, `standing` and `readiness`. All are listed in the metrics reference under Automation.
  - **Four alerts, shipped only when the automation area is part of the instance:** `AutomationBrokerAcceptedAnonymousClient` (critical: the broker let in a connection that presented no credential within the last fifteen minutes), `IntentReconcilerBoundaryNotHeld` (a pod has skipped every pass for ten minutes), `IntentEvaluationClaimsLost` (evaluations keep losing their claim before they complete) and `IntentEvaluationsStalled` (evaluations have failed more often than they completed over the last hour). The alert runbook has an entry for each.
  - **An automation pod that finds the broker accepting an anonymous client when it starts refuses to start**, as before, but first serves its metrics port, not ready, for 90 seconds, so the admission is scraped and `AutomationBrokerAcceptedAnonymousClient` is raised. It then exits with the reason in its log and keeps restarting until the broker refuses anonymous clients.
  - The automation area's database gains two tables on upgrade (`intent_runtime`, `intent_plans`). The migration only adds them.

## es

- **El área de automatización evalúa las intenciones publicadas (vista previa).** Cada 15 segundos, cada pod de automatización reclama las intenciones publicadas que toca evaluar y evalúa cada una, como máximo dos a la vez por pod. Una evaluación solo lee de device-management (los miembros del grupo de destino y lo que tienen, si el propietario de la intención sigue cumpliendo los requisitos y si podría iniciarse un cambio masivo en el inquilino) y registra en la propia base de datos del área de automatización lo que haría la intención. Ninguna intención actúa sobre un dispositivo en esta versión.
  - **Un pod que no mantiene el límite del broker no evalúa nada.** Mientras no puede demostrar que el broker rechaza a un cliente anónimo, cada pasada se omite: no reclama ninguna intención y no pide nada a device-management. La evaluación se reanuda por sí sola.
  - **Durante una actualización desde v1.10**, una evaluación que llega a un pod de device-management de la versión anterior no registra nada y se vuelve a intentar más tarde.
  - **Métricas nuevas.** `devicechain_automation_intent_evaluations_total{outcome,code}` cuenta cada evaluación según cómo terminó, y `devicechain_automation_intent_reconciler_passes_total{outcome}` cuenta las pasadas (`skipped` es una pasada en un pod que no mantiene el límite). `devicechain_automation_intent_seam_calls_total` cuenta ahora también las llamadas que hacen las evaluaciones, bajo las operaciones `page`, `preview`, `standing` y `readiness`. Todas figuran en la referencia de métricas, en Automatización.
  - **Cuatro alertas, que solo se incluyen cuando el área de automatización forma parte de la instancia:** `AutomationBrokerAcceptedAnonymousClient` (crítica: el broker dejó entrar, en los últimos quince minutos, una conexión que no presentó ninguna credencial), `IntentReconcilerBoundaryNotHeld` (un pod ha omitido todas las pasadas durante diez minutos), `IntentEvaluationClaimsLost` (las evaluaciones siguen perdiendo su reclamación antes de completarse) e `IntentEvaluationsStalled` (durante la última hora las evaluaciones han fallado más veces de las que se han completado). La guía de alertas tiene una entrada para cada una.
  - **Un pod de automatización que al arrancar encuentra que el broker acepta a un cliente anónimo se niega a arrancar**, como antes, pero primero sirve su puerto de métricas, sin estar listo, durante 90 segundos, de modo que la admisión se recoge y se activa `AutomationBrokerAcceptedAnonymousClient`. Después termina, con el motivo en su registro, y se reinicia una y otra vez hasta que el broker rechaza a los clientes anónimos.
  - La base de datos del área de automatización gana dos tablas al actualizarse (`intent_runtime`, `intent_plans`). La migración solo las añade.

## zh-CN

- **自动化区域会评估已发布的意图（预览）。** 每个自动化 Pod 每 15 秒认领到期的已发布意图并逐个评估，每个 Pod 同时最多评估两个。评估只读取 device-management（目标组的成员及其持有的值、意图的所有者是否仍符合条件，以及租户内是否可以启动批量变更），并把该意图将要执行的操作记录在自动化区域自己的数据库中。在此版本中，任何意图都不会对设备执行操作。
  - **未保持代理边界的 Pod 不会评估任何意图。** 在它无法证明代理会拒绝匿名客户端期间，每一轮都会被跳过：不认领任何意图，也不向 device-management 发出任何请求。评估会自行恢复。
  - **从 v1.10 升级期间**，到达旧版本 device-management Pod 的评估不会记录任何内容，并会在稍后重试。
  - **新增指标。** `devicechain_automation_intent_evaluations_total{outcome,code}` 按结束方式统计每次评估，`devicechain_automation_intent_reconciler_passes_total{outcome}` 统计各轮执行（`skipped` 表示所在 Pod 未保持边界的一轮）。`devicechain_automation_intent_seam_calls_total` 现在也统计评估发起的调用，对应操作 `page`、`preview`、`standing` 和 `readiness`。这些指标都列在指标参考的“自动化”一节中。
  - **四条告警，仅当自动化区域属于该实例时才会随附：** `AutomationBrokerAcceptedAnonymousClient`（严重：代理在最近十五分钟内放行了一个未出示任何凭据的连接）、`IntentReconcilerBoundaryNotHeld`（某个 Pod 连续十分钟跳过了每一轮）、`IntentEvaluationClaimsLost`（评估在完成之前不断丢失认领）和 `IntentEvaluationsStalled`（最近一小时内评估失败的次数多于完成的次数）。告警手册中每条告警都有对应条目。
  - **自动化 Pod 启动时如果发现代理接受匿名客户端，会拒绝启动**（与之前相同），但会先以未就绪状态提供 90 秒的指标端口，使这次放行被抓取并触发 `AutomationBrokerAcceptedAnonymousClient`。随后它退出，原因记录在其日志中，并会不断重启，直到代理拒绝匿名客户端。
  - 升级时，自动化区域的数据库会新增两张表（`intent_runtime`、`intent_plans`）。该迁移只会添加这些表。
