---
section: whats-new
---

## en

- **Declared intents (Preview).** The automation area now serves the intent resource: an intent declares one configuration value a published dynamic device group should hold. Queries `intent`, `intents` and `intentVersions` need `intent:read`; the mutations `createIntent`, `replaceIntentDraft`, `publishIntent`, `rollbackIntent`, `suspendIntent`, `resumeIntent` and `retireIntent` need `intent:write`, and `publishIntent` and `rollbackIntent` need `device:read` as well. `suspendIntent` is also allowed with `alarm:write`.
  - **An intent does not write to devices in this release.** A published intent is in `SHADOW`: it is observed and reported on, never acted on, and no intent can reach `ACTIVE`.
  - **Publishing is refused while it cannot be checked.** It needs device-management's answer about the target and about every other live intent on the same key and class, and refuses an overlap (`OVERLAPPING_INTENT`) and every missing answer (`DEPENDENCY_UNAVAILABLE`). During an upgrade from v1.10, a publish that reaches a device-management pod of the earlier release is refused `DEPENDENCY_UNAVAILABLE`; publish again once the upgrade has finished. The metric `devicechain_automation_intent_seam_calls_total{op,result}` counts every call publishing makes to device-management, each retry included, by its outcome. Failed service-token mints are not seam calls and are excluded; `deadline` means the publish deadline expired, while caller cancellation is counted as `error`.
  - Only a person changes an intent: every mutation is refused to an agent or a service token (`AGENT_NOT_PERMITTED`). A tenant holds at most 50 intents that are not retired. There is no delete: a retired intent's token is never reused.
  - The automation area's database gains three tables on upgrade (`intents`, `intent_versions`, `intent_events`). The migration only adds them.

## es

- **Intenciones declaradas (vista previa).** El área de automatización ofrece ahora el recurso de intenciones: una intención declara un valor de configuración que debe tener un grupo dinámico de dispositivos publicado. Las consultas `intent`, `intents` e `intentVersions` requieren `intent:read`; las mutaciones `createIntent`, `replaceIntentDraft`, `publishIntent`, `rollbackIntent`, `suspendIntent`, `resumeIntent` y `retireIntent` requieren `intent:write`, y `publishIntent` y `rollbackIntent` requieren además `device:read`. `suspendIntent` también se permite con `alarm:write`.
  - **Una intención no escribe en los dispositivos en esta versión.** Una intención publicada está en `SHADOW`: se observa y se informa sobre ella, nunca actúa, y ninguna intención puede llegar a `ACTIVE`.
  - **La publicación se rechaza mientras no se puede comprobar.** Necesita la respuesta de device-management sobre el destino y sobre cada otra intención activa con la misma clave y clase, y rechaza un solapamiento (`OVERLAPPING_INTENT`) y cualquier respuesta que falte (`DEPENDENCY_UNAVAILABLE`). Durante una actualización desde v1.10, una publicación que llega a un pod de device-management de la versión anterior se rechaza con `DEPENDENCY_UNAVAILABLE`; vuelva a publicar cuando la actualización haya terminado. La métrica `devicechain_automation_intent_seam_calls_total{op,result}` cuenta cada llamada que la publicación hace a device-management, incluido cada reintento, según su resultado. Los fallos al emitir el token de servicio no son llamadas al punto de observación y se excluyen; `deadline` indica que venció el plazo de publicación, mientras que la cancelación del solicitante se cuenta como `error`.
  - Solo una persona cambia una intención: cada mutación se rechaza a un agente o a un token de servicio (`AGENT_NOT_PERMITTED`). Un inquilino tiene como máximo 50 intenciones que no estén retiradas. No hay borrado: el token de una intención retirada nunca se reutiliza.
  - La base de datos del área de automatización gana tres tablas al actualizarse (`intents`, `intent_versions`, `intent_events`). La migración solo las añade.

## zh-CN

- **声明式意图（预览）。** 自动化区域现在提供意图资源：一个意图声明某个已发布的动态设备组应持有的一个配置值。查询 `intent`、`intents` 和 `intentVersions` 需要 `intent:read`；变更 `createIntent`、`replaceIntentDraft`、`publishIntent`、`rollbackIntent`、`suspendIntent`、`resumeIntent` 和 `retireIntent` 需要 `intent:write`，其中 `publishIntent` 和 `rollbackIntent` 还需要 `device:read`。`suspendIntent` 也可以用 `alarm:write` 执行。
  - **在此版本中，意图不会写入设备。** 已发布的意图处于 `SHADOW` 状态：只会被观察和报告，从不执行操作，任何意图都无法进入 `ACTIVE`。
  - **无法检查时，发布会被拒绝。** 发布需要 device-management 对目标以及同一键和类别上其他每个有效意图的答复；存在重叠时拒绝（`OVERLAPPING_INTENT`），任何答复缺失时也拒绝（`DEPENDENCY_UNAVAILABLE`）。从 v1.10 升级期间，如果发布请求到达旧版本的 device-management Pod，会以 `DEPENDENCY_UNAVAILABLE` 拒绝；请在升级完成后重新发布。指标 `devicechain_automation_intent_seam_calls_total{op,result}` 按结果统计发布向 device-management 发起的每次调用，包括每次重试。服务令牌签发失败时并未调用观测接口，因此不计入该指标；`deadline` 表示发布截止时间已到，调用方取消则计为 `error`。
  - 只有人员可以更改意图：所有变更都会拒绝代理或服务令牌（`AGENT_NOT_PERMITTED`）。一个租户最多持有 50 个未退役的意图。没有删除操作：已退役意图的令牌永远不会被重用。
  - 升级时，自动化区域的数据库会新增三张表（`intents`、`intent_versions`、`intent_events`）。该迁移只会添加这些表。
