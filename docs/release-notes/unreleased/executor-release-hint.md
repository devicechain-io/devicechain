---
section: whats-new
---

## en

- **A narrower hint when approving an executor release.** `dcctl` suggests running this release's `dcctl install` first only when the cluster refuses the `spec.approvedReleases` field itself, which means its ExecutorEnrollment definition predates approved releases. A refusal of any other field, or of a duplicate field, is now reported as it is, without that suggestion.

## es

- **Una sugerencia más precisa al aprobar una versión del ejecutor.** `dcctl` sugiere ejecutar primero el `dcctl install` de esta versión solo cuando el clúster rechaza el propio campo `spec.approvedReleases`, lo que indica que su definición de ExecutorEnrollment es anterior a las versiones aprobadas. El rechazo de cualquier otro campo, o de un campo duplicado, ahora se informa tal cual, sin esa sugerencia.

## zh-CN

- **批准执行器版本时的提示更加精确。** 只有当集群拒绝 `spec.approvedReleases` 字段本身（说明其 ExecutorEnrollment 定义早于已批准版本功能）时，`dcctl` 才会建议先运行本版本的 `dcctl install`。其他字段或重复字段被拒绝时，现在会按原样报告，不再附带该建议。
