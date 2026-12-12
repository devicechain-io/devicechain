---
section: whats-new
---

## en

- **A narrower hint when approving an executor release.** `dcctl` suggests running this release's `dcctl install` when Kubernetes returns a BadRequest with the diagnostic `unknown field "spec.approvedReleases"`.
- **Executor decisions use live Kubernetes reads.** When an operation needs the target `Instance`, the executor reads it directly from the API server. Before recording a decision, the executor also checks the live `InstanceOperation`. If the live operation already has a terminal outcome, the executor leaves its status as recorded and records no additional decision in `dc_executor_decisions_total`.

## es

- **Una sugerencia más precisa al aprobar una versión del ejecutor.** `dcctl` sugiere ejecutar el `dcctl install` de esta versión cuando Kubernetes devuelve un error BadRequest con el diagnóstico `unknown field "spec.approvedReleases"`.
- **El ejecutor toma decisiones con datos actuales de Kubernetes.** Cuando una operación necesita la `Instance` de destino, el ejecutor la consulta directamente en el servidor de la API. Antes de registrar una decisión, también consulta allí la `InstanceOperation`. Si la operación consultada en la API ya tiene un resultado definitivo, el ejecutor conserva el estado registrado y no añade otra decisión a `dc_executor_decisions_total`.

## zh-CN

- **批准执行器版本时的提示更加精确。** 当 Kubernetes 返回 BadRequest 且诊断信息包含 `unknown field "spec.approvedReleases"` 时，`dcctl` 会建议运行本版本的 `dcctl install`。
- **执行器根据 Kubernetes API 中的最新数据作出决定。** 如果操作需要查看目标 `Instance`，执行器会直接从 API 服务器读取它。记录决定前，执行器还会直接查询 `InstanceOperation`。如果从 API 读取的操作已有最终结果，执行器会保留已记录的状态，也不会在 `dc_executor_decisions_total` 中重复计数。
