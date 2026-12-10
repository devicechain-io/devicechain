---
section: whats-new
---

## en

- **A recovery code spent to re-authenticate is journalled, and a link refused in the wrong browser names its account.** A recovery code accepted when a person gives their password and a code again inside a session (to link a single sign-on account, replace their recovery codes, or remove their authenticator) now writes an `mfa_recovery_code_used` audit row labelled `reauth`, as a code spent to sign in already did (unlabelled). The `sso_refused` row written when a single sign-on link returns in a browser that did not start it now names the account the link was started for. On an upgraded pod, a link's return delivered in the wrong browser no longer uses up the link at any address (a pod of the previous release still does, until the upgrade completes), and a callback that cannot read its connection from the database answers with a 503 and leaves the sign-in or link to be retried, instead of using it up as an invalid one.

## es

- **Un código de recuperación usado para volver a autenticarse queda registrado, y una vinculación rechazada en el navegador equivocado nombra su cuenta.** Un código de recuperación aceptado cuando una persona vuelve a dar su contraseña y un código dentro de una sesión (para vincular una cuenta de inicio de sesión único, reemplazar sus códigos de recuperación o quitar su autenticador) escribe ahora una fila de auditoría `mfa_recovery_code_used` con la etiqueta `reauth`, como ya lo hacía un código usado para iniciar sesión (sin etiqueta). La fila `sso_refused` que se escribe cuando el retorno de una vinculación de inicio de sesión único llega a un navegador que no la inició nombra ahora la cuenta para la que se inició. En un pod actualizado, el retorno de una vinculación que llega al navegador equivocado ya no consume la vinculación en ninguna dirección (un pod de la versión anterior aún lo hace, hasta que termine la actualización), y un retorno que no puede leer su conexión de la base de datos responde con un 503 y deja el inicio de sesión o la vinculación para reintentarlo, en lugar de consumirlo como no válido.

## zh-CN

- **为重新验证而使用的恢复码会被记录，在错误浏览器中被拒绝的关联会记下其账户。** 当用户在会话内再次提供密码和验证码（用于关联单点登录账户、替换恢复码或移除身份验证器）且恢复码被接受时，现在会写入一条标签为 `reauth` 的 `mfa_recovery_code_used` 审计记录，与登录时使用恢复码已有的记录（无标签）一致。当单点登录关联的返回到达并非发起它的浏览器时写入的 `sso_refused` 记录，现在会记下该关联所属的账户。在已升级的 Pod 上，在错误浏览器中到达的关联返回，无论送达哪个地址，都不会再消耗该关联（在升级完成之前，旧版本 Pod 仍会消耗）；无法从数据库读取其连接的回调会以 503 响应，并保留登录或关联以便重试，而不是将其作为无效状态消耗掉。
