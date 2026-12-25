---
section: whats-new
order: 232
---

## en

- **New tenants get a generated ID.** The Console generates a UUID and shows it with a copy button, and `createTenant` generates one when you omit the token. If an answer is lost, a retry with the same ID confirms the tenant instead of creating a second one, so an API client that may retry should save and send its own UUID. `dcctl tenant create` does the same, and `--resume` resends a saved request. You can still choose an ID through the API, and existing tenants keep theirs.

## es

- **Los inquilinos nuevos reciben un ID generado.** La consola genera un UUID y lo muestra con un botón para copiarlo, y `createTenant` genera uno si omites el token. Si se pierde una respuesta, reintentar con el mismo ID confirma el inquilino en lugar de crear otro, así que un cliente de la API que pueda reintentar debe guardar y enviar su propio UUID. `dcctl tenant create` hace lo mismo, y `--resume` reenvía una solicitud guardada. Todavía puedes elegir un ID mediante la API, y los inquilinos existentes conservan el suyo.

## zh-CN

- **新租户使用生成的 ID。** 控制台会生成 UUID 并提供复制按钮；省略令牌时，`createTenant` 也会生成一个。如果答复丢失，使用同一 ID 重试会确认该租户，而不会再创建一个，因此可能重试的 API 客户端应保存并发送自己的 UUID。`dcctl tenant create` 的行为相同，`--resume` 会重新发送已保存的请求。你仍可通过 API 指定 ID，现有租户保留其 ID。
