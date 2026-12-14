---
section: whats-new
---

## en

- **Admission counts in `dcctl usage export` (Preview).** Add `--include-admissions ai`,
  `--include-admissions connectors` or `--include-admissions ai,connectors` to include daily
  counts by UTC receipt date. Each count has `LOWER_BOUND` quality, even when `complete`
  is true for events. Each selected service requires `usage:read`. If a requested report
  is unavailable during an upgrade, the export fails without publishing. The default CSV
  and JSON output stays unchanged.

## es

- **Recuentos de admisiones en `dcctl usage export` (versión preliminar).** Añade
  `--include-admissions ai`, `--include-admissions connectors` o `--include-admissions ai,connectors`
  para incluir los recuentos diarios por fecha de registro en UTC. Cada recuento tiene la calidad
  `LOWER_BOUND` (límite inferior), incluso cuando `complete` es verdadero para los eventos.
  Cada servicio seleccionado requiere `usage:read`. Si un informe solicitado no está disponible
  durante una actualización, la exportación falla sin publicar datos. La salida predeterminada
  en CSV y JSON se mantiene sin cambios.

## zh-CN

- **在 `dcctl usage export` 中导出准入计数（预览版）。** 添加 `--include-admissions ai`、
  `--include-admissions connectors` 或 `--include-admissions ai,connectors` 可按回执写入时的 UTC 日期
  导出每日计数。即使事件的 `complete` 为真，每项计数的质量仍为 `LOWER_BOUND`（下限）。
  每个所选服务都需要 `usage:read` 权限。升级期间如果所请求的报表不可用，导出将失败且不会发布数据。
  默认的 CSV 和 JSON 输出保持不变。
