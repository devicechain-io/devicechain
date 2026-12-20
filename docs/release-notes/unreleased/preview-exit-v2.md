---
section: whats-new
---

## en

- **Intent, hold and usage APIs.** The versioning policy covers the existing GraphQL operations for observing intents, previewing documents, managing intent drafts and published versions, reading shadow results and events, and recording control holds and checking what they would refuse. It also covers the MCP tools that read intent plans, configuration counts and events. Recorded holds still do not block changes. The two admin usage queries report daily whole-number lower bounds for inference admissions and connector dispatch attempts, including on days reported as zero.
- **Stable commands for setup, checks and fleet observation.** You can rely on the existing `dcctl setup` screens and exit codes, `dcctl doctor` checks and exit codes, `dcctl rollout-fence status` reports, `dcctl intent` read and lifecycle commands (including `preview`), and `dcctl usage export` for daily event usage. The observation-only `dcctl fleet-manager install` and `uninstall` commands, `FleetManager` record and observer chart values are also covered. An observer installed with the defaults can be updated and removed in `dc-fleet`, and uninstall keeps the namespace and the custom resource definition.
- **Bulk changes in the console.** You can rely on the existing workflow to review a plan, change one shared setting on a list of devices, and follow the change and its results. The change-type filter marks the kinds that are still in Preview.

## es

- **API de intenciones, retenciones y uso.** La política de versiones cubre las operaciones GraphQL existentes para observar intenciones, previsualizar documentos, gestionar borradores y versiones publicadas, leer resultados en sombra y eventos, y registrar retenciones de control y consultar qué rechazarían. También cubre las herramientas MCP que leen planes, recuentos de configuración y eventos de intención. Las retenciones registradas siguen sin bloquear cambios. Las dos consultas administrativas de uso informan de límites inferiores diarios en números enteros para las solicitudes de inferencia admitidas y los intentos de envío de conectores, incluso en los días con un recuento de cero.
- **Comandos estables para la instalación guiada, las comprobaciones y la observación de la flota.** Puedes confiar en las pantallas y códigos de salida de `dcctl setup`, las comprobaciones y códigos de salida de `dcctl doctor`, los informes de `dcctl rollout-fence status`, los comandos de consulta y ciclo de vida de `dcctl intent` (incluido `preview`) y `dcctl usage export` para el uso diario de eventos. La cobertura también incluye `dcctl fleet-manager install` y `uninstall` para el observador, el recurso `FleetManager` y los valores del chart del observador. Puedes actualizar y desinstalar en `dc-fleet` un observador instalado con los valores predeterminados. La desinstalación conserva el espacio de nombres y la definición del recurso personalizado.
- **Cambios masivos en la consola.** Puedes seguir usando el flujo actual para revisar un plan, cambiar un ajuste compartido en una lista de dispositivos y consultar el progreso y los resultados del cambio. El filtro de tipos de cambio marca los que siguen en vista previa.

## zh-CN

- **意图、控制保持和用量 API。** 版本策略涵盖现有 GraphQL 操作，包括观察意图、预览文档、管理草稿和已发布版本、读取影子评估结果和事件，以及记录控制保持并查看它会拒绝哪些操作。该策略也涵盖读取意图计划、配置计数和事件的 MCP 工具。已记录的控制保持仍不会阻止变更。两项管理用量查询分别提供按日统计的推理接纳次数和连接器发送尝试次数，结果均为整数下限，计数为零时也是如此。
- **引导式安装、检查和舰队观察命令现已稳定。** 兼容性保障涵盖 `dcctl setup` 的现有界面和退出码、`dcctl doctor` 的检查项和退出码、`dcctl rollout-fence status` 的报告、`dcctl intent` 的读取和生命周期命令（包括 `preview`），以及用于导出每日事件用量的 `dcctl usage export`。保障也涵盖仅用于观察的 `dcctl fleet-manager install` 和 `uninstall` 命令、`FleetManager` 记录及观察者的 chart 配置值。使用默认值安装的观察者可以在 `dc-fleet` 中升级和卸载，卸载会保留命名空间和自定义资源定义。
- **控制台中的批量变更。** 你可以继续使用现有流程审核计划、更改设备列表中的一项共享设置，并跟踪变更进度和结果。变更类型筛选器会标记仍处于预览阶段的类型。
