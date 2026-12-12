---
section: whats-new
---

## en

- **Removing a password now requires a usable single sign-on connection.** `clearPassword` used to accept an identity whose only link was to a connection that was enabled but no longer had an approved discovery document. That connection cannot start a sign-in, so the identity was left with no way in. The mutation now refuses that case, the same way it refuses a disabled connection. Approve the connection's discovery document first, then retry.
- **Second-factor re-authentication metric.** A re-authentication stopped because the sign-in ended before its code was checked is now counted in `credential_checks_total` with the outcome `error`. It was previously counted as `success`.

## es

- **Quitar una contraseña ahora requiere una conexión de inicio de sesión único utilizable.** Antes, `clearPassword` aceptaba una identidad cuyo único vínculo era una conexión habilitada sin documento de descubrimiento aprobado. Esa conexión no puede iniciar una sesión, así que la identidad se quedaba sin forma de entrar. La mutación ahora rechaza ese caso igual que el de una conexión deshabilitada. Aprueba primero el documento de descubrimiento de la conexión y vuelve a intentarlo.
- **Métrica de la reautenticación con segundo factor.** Si una reautenticación se detiene porque la sesión terminó antes de comprobar el código, ahora cuenta en `credential_checks_total` con el resultado `error`. Antes contaba como `success`.

## zh-CN

- **移除密码现在要求有可用的单点登录连接。** 以前，如果某个身份唯一的链接指向一个已启用、但发现文档未获批准的连接，`clearPassword` 仍会接受。这样的连接无法发起登录，身份因此失去所有登录方式。现在该变更会拒绝这种情况，与已禁用的连接一样处理。请先批准该连接的发现文档，然后重试。
- **第二因素重新验证的指标。** 如果登录会话在检查代码之前就已结束，导致重新验证中止，这次检查现在计入 `credential_checks_total`，结果为 `error`。以前计为 `success`。
