---
section: whats-new
---

## en

- When overlapping deletes reuse a notification channel or policy token, the slower request now returns `false` and leaves the replacement intact. Concurrent edits and renames return data only for the row they changed. An AI provider rename is refused if the provider changed after the request read it.

## es

- Si se reutiliza el token de un canal o una política de notificaciones durante dos eliminaciones simultáneas, la solicitud más lenta devuelve `false` y conserva el registro nuevo. Las ediciones y los cambios de nombre simultáneos devuelven datos solo del registro que modificaron. Se rechaza el cambio de nombre de un proveedor de IA si el proveedor cambió después de que la solicitud lo leyera.

## zh-CN

- 如果两次通知渠道或策略删除操作重叠，且期间复用了令牌，较慢的请求现在会返回 `false` 并保留新记录。并发编辑和重命名只返回各自修改的记录数据。如果 AI 提供商在重命名请求读取后发生变化，该请求将被拒绝。
