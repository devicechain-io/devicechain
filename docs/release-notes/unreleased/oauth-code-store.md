---
section: whats-new
order: 720
---

## en

- **Sign-in.** The OAuth token endpoint accepts a freshly issued code on every replica and answers `server_error` instead of `invalid_grant` when the code store does not respond. An invitation that expires while it is being accepted is refused. An interrupted single sign-on setup leaves no incomplete connection behind, and a default role cannot be deleted while it is being assigned. The dashboard viewer signs you out at once and warns you if the server has not confirmed within five seconds.

## es

- **Inicio de sesión.** El punto de conexión de tokens de OAuth acepta en cualquier réplica un código recién emitido y responde `server_error` en lugar de `invalid_grant` si el almacén de códigos no responde. Se rechaza una invitación que caduca mientras se está aceptando. Una configuración de SSO interrumpida no deja una conexión incompleta, y un rol predeterminado no se puede eliminar mientras se está asignando. El visor de paneles cierra la sesión de inmediato y avisa si el servidor no lo ha confirmado en cinco segundos.

## zh-CN

- **登录。** OAuth 令牌端点可在每个副本上接受刚签发的授权码；授权码存储没有响应时，会返回 `server_error` 而不是 `invalid_grant`。在接受过程中过期的邀请会被拒绝。中断的 SSO 设置不会留下不完整的连接，正在分配的默认角色也不能被删除。仪表板查看器会立即退出登录，如果服务器在五秒内未确认，会显示提示。
