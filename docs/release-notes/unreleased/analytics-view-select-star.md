---
section: before-upgrade
---

## en

- **`analytics.measurement_events` gains a column: check any `SELECT *` consumer.** The view now ends with a `text_value` column. A BI tool, export job or script that reads the view with `SELECT *`, or maps columns by position, sees one more column once the first updated pod has started; one that names its columns is unaffected, and pods still running the previous release leave the wider view alone during the rolling upgrade. Before upgrading, change such queries to name the columns they need, or confirm the consumer tolerates an extra trailing column.

## es

- **`analytics.measurement_events` incorpora una columna: revise cualquier consumidor de `SELECT *`.** La vista termina ahora con una columna `text_value`. Una herramienta de BI, un trabajo de exportación o un script que lea la vista con `SELECT *`, o que asigne las columnas por posición, verá una columna más en cuanto arranque el primer pod actualizado; el que nombra sus columnas no se ve afectado, y los pods que aún ejecutan la versión anterior dejan intacta la vista ampliada durante la actualización progresiva. Antes de actualizar, cambie esas consultas para que nombren las columnas que necesitan, o confirme que el consumidor tolera una columna adicional al final.

## zh-CN

- **`analytics.measurement_events` 新增一列：请检查所有使用 `SELECT *` 的消费方。** 该视图现在以 `text_value` 列结尾。用 `SELECT *` 读取该视图、或按位置映射列的 BI 工具、导出任务或脚本，在第一个已更新的 Pod 启动后会多看到一列；显式列出列名的查询不受影响，滚动升级期间仍运行上一版本的 Pod 不会改动这个更宽的视图。升级前，请把这类查询改为显式列出所需的列，或确认消费方能容忍末尾多出的一列。
