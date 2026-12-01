---
section: whats-new
---

## en

- **The analytics view of measurements now exposes `text_value`.** `analytics.measurement_events` gains a `text_value` column holding the value of a `STRING` reading; it is `NULL` for numeric readings, whose value stays in `value`. This replaces the earlier note that the view does not expose the text column. The column is added when the first updated pod starts, and pods still running the previous release leave the wider view alone during a rolling upgrade, so BI queries that name their columns keep working. Queries written as `SELECT *` will see one more column.

## es

- **La vista analítica de las mediciones ahora expone `text_value`.** `analytics.measurement_events` incorpora la columna `text_value`, que contiene el valor de una lectura `STRING`; es `NULL` en las lecturas numéricas, cuyo valor sigue en `value`. Esto sustituye la nota anterior según la cual la vista no expone la columna de texto. La columna se añade cuando arranca el primer pod actualizado, y los pods que aún ejecutan la versión anterior dejan intacta la vista ampliada durante una actualización progresiva, de modo que las consultas de BI que nombran sus columnas siguen funcionando. Las consultas escritas como `SELECT *` verán una columna más.

## zh-CN

- **测量值的分析视图现在公开 `text_value`。** `analytics.measurement_events` 新增 `text_value` 列，保存 `STRING` 读数的值；数值读数的该列为 `NULL`，其值仍在 `value` 中。这取代了此前“该视图不提供文本列”的说明。该列在第一个已更新的 Pod 启动时添加；滚动升级期间，仍运行上一版本的 Pod 不会改动这个更宽的视图，因此显式列出列名的 BI 查询继续有效。以 `SELECT *` 编写的查询将多看到一列。
