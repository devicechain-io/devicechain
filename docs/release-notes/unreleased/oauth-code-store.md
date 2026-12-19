---
section: whats-new
---

## en

- **OAuth sign-in on replicated messaging.** An authorization code is now looked up on the messaging leader, so a replica that is slightly behind cannot reject a code that was just issued. When the code store does not answer, the token endpoint returns `server_error` instead of `invalid_grant`. The redirects that carry a code or an error are marked `no-store` and `no-referrer`.

## es

- **Inicio de sesión OAuth con mensajería replicada.** El código de autorización ahora se consulta en el líder de mensajería, de modo que una réplica ligeramente atrasada no puede rechazar un código recién emitido. Si el almacén de códigos no responde, el endpoint de tokens devuelve `server_error` en lugar de `invalid_grant`. Las redirecciones que llevan un código o un error se marcan como `no-store` y `no-referrer`.

## zh-CN

- **复制消息系统下的 OAuth 登录。** 授权码现在从消息系统的主节点读取，因此稍有滞后的副本不会拒绝刚刚签发的授权码。当授权码存储没有响应时，令牌端点返回 `server_error`，而不是 `invalid_grant`。携带授权码或错误的重定向会标记为 `no-store` 和 `no-referrer`。
