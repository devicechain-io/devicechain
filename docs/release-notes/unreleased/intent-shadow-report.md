---
section: whats-new
---

## en

- **An intent's recorded plans and its shadow report are served (Preview).** Two queries on the automation GraphQL API read what an intent's evaluations recorded. Both need `intent:read`, write nothing and ask device-management nothing.
  - `intentPlans(token, criteria)` lists the intent's recorded plans, newest first, across its published versions: the devices in the target by outcome, the size of the bulk change the intent would have created, and the devices that joined or left the target. A plan is recorded only when an evaluation observes something different from the last one.
  - `intentShadowReport(token, from, to)` sums a window given as RFC 3339 timestamps, `from` included and `to` excluded (by default, now): the plans recorded, the bulk changes the intent would have created and the devices they would have carried, each time its status became `BLOCKED` by code, the time it held each status (the times add up to the window), each change of its owner's standing, and how long it has been in `SHADOW`. A window that does not parse or does not end after it begins is refused `INVALID_WINDOW`, and one holding more than 20,000 of the intent's recorded status and lifecycle changes is refused `WINDOW_TOO_LARGE`.
  - Every count is from the desired record: the configuration DeviceChain holds for each device, not what the device has reported. Nothing in a report was done to a device.
  - **In dcctl (Preview)**, `intent status TOKEN` shows the current evaluation status and epoch, `intent plans TOKEN --page-number N --page-size N` reads one page of recorded plans, and `intent shadow-report TOKEN --from TIME [--to TIME]` shows the report. Each supports table and JSON output.
  - **During an upgrade from v1.11**, an automation pod of v1.11 does not serve `Intent.status`, `intentPlans` or `intentShadowReport`, and answers a query naming them with an error that the field is not defined. Ask again once the upgrade has finished.

## es

- **Se ofrecen los planes registrados de una intención y su informe de sombra (vista previa).** Dos consultas de la API GraphQL de automatización leen lo que registraron las evaluaciones de una intención. Ambas requieren `intent:read`, no escriben nada y no preguntan nada a device-management.
  - `intentPlans(token, criteria)` enumera los planes registrados de la intención, del más reciente al más antiguo, de todas sus versiones publicadas: los dispositivos del destino según el resultado, el tamaño del cambio masivo que habría creado la intención y los dispositivos que entraron en el destino o salieron de él. Solo se registra un plan cuando una evaluación observa algo distinto de la anterior.
  - `intentShadowReport(token, from, to)` resume una ventana indicada con marcas de tiempo RFC 3339, con `from` incluido y `to` excluido (por defecto, ahora): los planes registrados, los cambios masivos que habría creado la intención y los dispositivos que habrían incluido, cada vez que su estado pasó a `BLOCKED` por código, el tiempo que mantuvo cada estado (los tiempos suman la ventana), cada cambio en la situación de su propietario y cuánto tiempo lleva en `SHADOW`. Una ventana que no se puede interpretar o que no termina después de empezar se rechaza con `INVALID_WINDOW`, y una que contiene más de 20 000 cambios de estado y de ciclo de vida registrados de la intención se rechaza con `WINDOW_TOO_LARGE`.
  - Todos los recuentos proceden del registro deseado: la configuración que DeviceChain conserva para cada dispositivo, no lo que el dispositivo ha informado. Nada de lo que figura en un informe se hizo en un dispositivo.
  - **En dcctl (vista previa)**, `intent status TOKEN` muestra el estado actual de la evaluación y la época, `intent plans TOKEN --page-number N --page-size N` lee una página de planes registrados e `intent shadow-report TOKEN --from TIME [--to TIME]` muestra el informe. Los tres admiten salida en tabla y en JSON.
  - **Durante una actualización desde v1.11**, un pod de automatización de v1.11 no ofrece `Intent.status`, `intentPlans` ni `intentShadowReport`, y responde a una consulta que los nombra con un error que indica que el campo no está definido. Vuelve a consultar cuando la actualización haya terminado.

## zh-CN

- **现在提供意图已记录的计划及其影子报告（预览）。** 自动化 GraphQL API 上的两个查询读取意图的评估所记录的内容。两者都需要 `intent:read`，不写入任何内容，也不向 device-management 发出任何请求。
  - `intentPlans(token, criteria)` 按从新到旧的顺序列出意图在其所有已发布版本中记录的计划：目标中按结果统计的设备、该意图将会创建的批量变更的规模，以及加入或离开目标的设备。只有当评估观察到的内容与上一次不同时才会记录计划。
  - `intentShadowReport(token, from, to)` 汇总以 RFC 3339 时间戳指定的时间窗口，包含 `from`、不包含 `to`（默认为当前时间）：记录的计划数、该意图将会创建的批量变更及其将包含的设备数、其状态按代码每次变为 `BLOCKED` 的次数、其保持每个状态的时长（各时长之和等于该窗口）、其所有者资格的每次变化，以及它已处于 `SHADOW` 的时长。无法解析或结束时间不晚于开始时间的窗口会以 `INVALID_WINDOW` 拒绝，包含该意图超过 20,000 条已记录的状态和生命周期变化的窗口会以 `WINDOW_TOO_LARGE` 拒绝。
  - 所有计数都来自期望记录：即 DeviceChain 为每台设备保存的配置，而非设备上报的内容。报告中的任何内容都没有在设备上执行。
  - **在 dcctl 中（预览）**，`intent status TOKEN` 显示当前评估状态和纪元，`intent plans TOKEN --page-number N --page-size N` 读取一页已记录的计划，`intent shadow-report TOKEN --from TIME [--to TIME]` 显示报告。三个命令都支持表格和 JSON 输出。
  - **从 v1.11 升级期间**，v1.11 的自动化 Pod 不提供 `Intent.status`、`intentPlans` 或 `intentShadowReport`，对引用它们的查询会返回字段未定义的错误。请在升级完成后重新查询。
