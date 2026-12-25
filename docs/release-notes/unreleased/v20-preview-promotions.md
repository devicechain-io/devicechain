---
section: whats-new
order: 100
---

## en

- **These interfaces leave Preview in v2.0.** The [versioning policy](./versioning-policy.md) now covers them:
  - **Commands and approvals:** in-session `stepUp`, and `originClass` evidence on commands and batches.
  - **Backups:** stream and object backups, with verification and restore planning.
  - **Devices:** in-place X.509 renewal, and profile capability discovery and authoring with the lighting vocabulary.
  - **AI agents:** the MCP skill names, resource URIs and prompt names, and the MCP tools that read intent plans, details, version history, shadow reports, configuration counts and events.
  - **Intents, holds and usage:** the automation area's opt-in entry point and `automationInfo`, the GraphQL operations that observe, preview, draft and publish intents and read shadow results, the operations that record control holds and check what they would refuse, and the two admin usage queries. Those report daily lower bounds, in whole numbers.
  - **Commands of `dcctl`:** `setup` and `doctor` with their exit codes, `rollout-fence status`, the `intent` read and lifecycle commands including `preview`, `usage export` for daily event usage, and the observation-only `fleet-manager install` and `uninstall` with the `FleetManager` record and observer chart values.
  - **Console:** the German language.
- **Still in Preview:** control enforcement, pending holds, intent promotion review, intent activation, rollout-fence writes, the optional Fleet provider and `dcctl usage export --include-admissions`.

## es

- **Estas interfaces salen de la vista previa en v2.0.** La [política de versiones](./versioning-policy.md) las cubre ahora:
  - **Comandos y aprobaciones:** la verificación `stepUp` dentro de la sesión y la evidencia `originClass` de comandos y lotes.
  - **Copias de seguridad:** las copias de streams y objetos, con verificación y planificación de la restauración.
  - **Dispositivos:** la renovación X.509 en el mismo dispositivo, y el descubrimiento y la edición de capacidades de perfil con el vocabulario de iluminación.
  - **Agentes de IA:** los nombres de skills de MCP, las URI de recursos y los nombres de prompts, y las herramientas MCP que leen planes de intención, detalles, historial de versiones, informes en modo sombra, recuentos de configuración y eventos.
  - **Intenciones, retenciones y uso:** la habilitación opcional del área de automatización y `automationInfo`, las operaciones GraphQL que observan, previsualizan, redactan y publican intenciones y leen los resultados en modo sombra, las que registran retenciones de control y consultan qué rechazarían, y las dos consultas administrativas de uso. Estas informan de límites inferiores diarios en números enteros.
  - **Comandos de `dcctl`:** `setup` y `doctor` con sus códigos de salida, `rollout-fence status`, los comandos de consulta y ciclo de vida de `intent`, incluido `preview`, `usage export` para el uso diario de eventos, y `fleet-manager install` y `uninstall` para el observador, con el recurso `FleetManager` y los valores del chart del observador.
  - **Consola:** el idioma alemán.
- **Siguen en vista previa:** la aplicación de las retenciones de control, las retenciones pendientes, la revisión para la promoción de intenciones, la activación de intenciones, las escrituras de `rollout-fence`, el proveedor de flota opcional y `dcctl usage export --include-admissions`.

## zh-CN

- **以下接口在 v2.0 退出预览。** [版本策略](./versioning-policy.md)现在涵盖它们：
  - **命令和审批：** 会话内 `stepUp`，以及命令和批次的 `originClass` 证据。
  - **备份：** 流和对象备份，包括验证和恢复规划。
  - **设备：** X.509 就地续期，以及配置文件能力发现和编写，含照明词汇。
  - **AI 代理：** MCP 技能名称、资源 URI 和提示名称，以及读取意图计划、详情、版本历史、影子报告、配置计数和事件的 MCP 工具。
  - **意图、保持和用量：** 自动化区域的按需启用入口和 `automationInfo`；用于观察、预览、起草和发布意图以及读取影子评估结果的 GraphQL 操作；用于记录控制保持并查看它会拒绝哪些操作的 GraphQL 操作；以及两项管理用量查询，它们按日报告整数下限。
  - **`dcctl` 命令：** `setup` 和 `doctor` 及其退出码、`rollout-fence status`、`intent` 的读取和生命周期命令（包括 `preview`）、用于导出每日事件用量的 `usage export`，以及仅用于观察的 `fleet-manager install` 和 `uninstall`，连同 `FleetManager` 记录和观察器的 chart 配置值。
  - **控制台：** 德语。
- **仍处于预览阶段：** 控制保持的强制执行、待处理的保持、意图晋升审核、意图激活、`rollout-fence` 的写入操作、可选的舰队提供方，以及 `dcctl usage export --include-admissions`。
