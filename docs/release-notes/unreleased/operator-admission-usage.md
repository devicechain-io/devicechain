---
section: whats-new
---

## en

- **Daily AI and connector usage (Preview).** Operators with `usage:read` can query
  `tenantInferenceUsage` and `tenantConnectorUsage` on the respective admin APIs with an identity
  token. Counts are lower bounds by UTC receipt date, even on days that show zero. During a rolling
  upgrade, treat a missing query or endpoint as unavailable coverage.

## es

- **Uso diario de IA y conectores (versión preliminar).** Los operadores con `usage:read` pueden
  consultar `tenantInferenceUsage` y `tenantConnectorUsage` en las respectivas API de administración
  con un token de identidad. Los recuentos son límites inferiores por fecha de registro en UTC,
  incluso los días con valor cero. Si falta una consulta o un punto de acceso durante una actualización
  gradual, los datos correspondientes no están disponibles.

## zh-CN

- **AI 和连接器每日用量（预览版）。** 拥有 `usage:read` 权限的运维人员可以使用身份令牌，
  在各自的管理 API 上查询 `tenantInferenceUsage` 和 `tenantConnectorUsage`。
  计数按回执写入时的 UTC 日期汇总，仅表示用量下限，即使计数为零也如此。
  滚动升级期间，如果查询或端点不存在，应将相应数据视为不可用。
