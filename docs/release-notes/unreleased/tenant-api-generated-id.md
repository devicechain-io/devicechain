---
section: whats-new
---

## en

- **Generated tenant IDs in the admin API.** `createTenant` generates a UUIDv4 when its token is omitted or null. Clients that may retry should save and send their own UUID. Explicit IDs still work.

## es

- **IDs de inquilino generados en la API de administración.** `createTenant` genera un UUIDv4 si se omite el token o se envía null. Los clientes que puedan reintentar deben guardar y enviar su propio UUID. Los IDs explícitos siguen funcionando.

## zh-CN

- **管理 API 生成租户 ID。** 省略令牌或传入 null 时，`createTenant` 会生成一个 UUIDv4。可能重试的客户端应保存并发送自己的 UUID。显式指定 ID 的方式仍然有效。
