---
section: whats-new
---

## en

- **NATS startup failures.** Services promptly report permanent startup connection failures, including login refusals, and keep the existing startup deadline before exiting. Startup errors and the connection messages the services log redact URL credentials and raw broker error text. Warnings about dialling stream leaders still log the raw error.

## es

- **Fallos de inicio de NATS.** Los servicios informan de inmediato de los fallos permanentes de conexión durante el inicio, incluidos los rechazos de inicio de sesión, y mantienen el plazo de inicio existente antes de salir. Los errores de inicio y los mensajes de conexión que registran los servicios ocultan las credenciales de las URL y el texto original de los errores del bróker. Las advertencias sobre la conexión con los líderes de flujo siguen registrando el error original.

## zh-CN

- **NATS 启动失败。** 服务会立即报告启动期间的永久连接失败（包括登录被拒绝），并在现有启动期限到达后才退出。启动错误和服务记录的连接消息会隐藏 URL 中的凭据以及代理返回的原始错误文本。连接流领导者时的警告仍会记录原始错误。
