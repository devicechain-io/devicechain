---
section: whats-new
---

## en

- **A narrower hint when approving an executor release.** `dcctl` suggests running this release's `dcctl install` when Kubernetes returns a BadRequest with the diagnostic `unknown field "spec.approvedReleases"`.
- **Executor decisions use live Kubernetes reads.** When an operation needs the target `Instance`, the executor reads it directly from the API server. Before recording a decision, the executor also checks the live `InstanceOperation`. If it already has a terminal outcome, the executor skips the decision and status write, so a stale cache entry no longer reports the same refusal again or increments `dc_executor_decisions_total` for it.

## es

- **Una sugerencia más precisa al aprobar una versión del ejecutor.** `dcctl` sugiere ejecutar el `dcctl install` de esta versión cuando Kubernetes devuelve un error BadRequest con el diagnóstico `unknown field "spec.approvedReleases"`.
- **El ejecutor toma decisiones con datos actuales de Kubernetes.** Cuando una operación necesita la `Instance` de destino, el ejecutor la consulta directamente en el servidor de la API. Antes de registrar una decisión, también consulta allí la `InstanceOperation`. Si la operación ya tiene un resultado definitivo, el ejecutor omite la decisión y la escritura del estado. Así, una entrada obsoleta de la caché deja de generar un aviso de rechazo duplicado o un incremento adicional de `dc_executor_decisions_total`.

## zh-CN

- **批准执行器版本时的提示更加精确。** 当 Kubernetes 返回 BadRequest 且诊断信息包含 `unknown field "spec.approvedReleases"` 时，`dcctl` 会建议运行本版本的 `dcctl install`。
- **执行器根据 Kubernetes API 中的最新数据作出决定。** 如果操作需要查看目标 `Instance`，执行器会直接从 API 服务器读取它。记录决定前，执行器还会直接查询 `InstanceOperation`。如果该操作已有最终结果，执行器会跳过这次决定和状态写入，因此过时的缓存条目不会再次报告同一次拒绝，也不会为它重复增加 `dc_executor_decisions_total` 的计数。
