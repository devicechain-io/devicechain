---
section: whats-new
order: 716
---

## en

- **Clearer NATS login errors.** Services report a permanent startup failure, such as a refused login, at once instead of only at the startup deadline, and keep credentials out of these messages. If a static NATS login lacks a permissions block, the configuration check names it. Correct it with the document that `dcctl broker permissions` generates.

## es

- **Errores de acceso a NATS más claros.** Los servicios informan de inmediato de un fallo permanente al arrancar, como un acceso rechazado, en lugar de hacerlo solo al vencer el plazo de arranque, y excluyen las credenciales de esos mensajes. Si a una cuenta estática de NATS le falta el bloque de permisos, la comprobación de la configuración indica cuál es. Corrígela con el documento que genera `dcctl broker permissions`.

## zh-CN

- **更清晰的 NATS 登录错误。** 服务会立即报告启动时的永久故障（例如登录被拒绝），而不是等到启动期限结束，并且不会在这些消息中包含凭据。如果静态 NATS 登录账号缺少权限块，配置检查会指出该账号。请使用 `dcctl broker permissions` 生成的文档进行修正。
