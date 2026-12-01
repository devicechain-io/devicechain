---
section: whats-new
---

## en

- **Event search cursors.** The `events` GraphQL query now returns an optional `endCursor`. Pass it as `after` with the same filters to continue without repeating events when delayed events arrive ahead of the previous page boundary. Invalid cursors and cursors from another tenant are rejected. Existing page-number and OFFSET paging remain unchanged.

## es

- **Cursores de búsqueda de eventos.** La consulta GraphQL `events` ahora devuelve un `endCursor` opcional. Páselo como `after` con los mismos filtros para continuar sin repetir eventos cuando lleguen eventos retrasados antes del límite de la página anterior. Se rechazan los cursores no válidos y los de otro inquilino. La paginación existente por número de página y OFFSET se mantiene sin cambios.

## zh-CN

- **事件搜索游标。** GraphQL 查询 `events` 现在返回可选的 `endCursor`。使用相同筛选条件，将其作为 `after` 传入，即可在延迟事件插入到上一页边界之前时继续翻页，避免重复显示事件。无效游标和来自其他租户的游标会被拒绝。现有的页码和 OFFSET 分页方式保持不变。
