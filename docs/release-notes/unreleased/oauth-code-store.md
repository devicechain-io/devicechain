---
section: whats-new
---

## en

- **OAuth sign-in accepts freshly issued codes across replicas.** The token endpoint looks up authorization codes on the messaging leader so replica lag never makes a fresh code look invalid. When the code store does not answer, the endpoint returns `server_error` instead of `invalid_grant`. Redirects that carry a code or an error are marked `no-store` and `no-referrer`.

## es

- **El inicio de sesión OAuth acepta códigos recién emitidos en todas las réplicas.** El punto de conexión de tókenes consulta los códigos de autorización en el líder de mensajería para que el retraso de una réplica no invalide un código recién emitido. Si el almacén de códigos no responde, devuelve `server_error` en lugar de `invalid_grant`. Las redirecciones que llevan un código o un error se marcan como `no-store` y `no-referrer`.

## zh-CN

- **OAuth 登录可在各副本上接受刚签发的授权码。** 令牌端点从消息系统的主节点读取授权码，避免副本延迟导致刚签发的授权码被判定为无效。如果授权码存储没有响应，端点会返回 `server_error`，而不是 `invalid_grant`。携带授权码或错误的重定向会标记为 `no-store` 和 `no-referrer`。
