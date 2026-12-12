---
section: whats-new
---

## en

- **Removing a password now requires a usable single sign-on connection.** Updated pods refuse `clearPassword` when the identity's only eligible SSO connection is disabled or lacks an approved discovery document. During a rolling upgrade, older pods can still clear the password if that connection is enabled but lacks approval, leaving the identity without a way to sign in. Verify that the linked connection can start a sign-in before clearing the password during the rollout.
- **Combined member-access reductions follow the scope-only rule.** When the role set stays the same, `setMemberAccess` can keep or narrow the member's scope under the same rules as `setMemberScope`. Changing the role set still requires permission to assign the requested roles. Widening the scope while retaining a delegated alarm acknowledgement grant still requires `alarm:write` and `role:write`.
- **Second-factor re-authentication metric.** A re-authentication stopped because the sign-in ended before its code was checked is now counted in `credential_checks_total` with the outcome `error`. It was previously counted as `success`.

## es

- **Quitar una contraseña ahora requiere una conexión de inicio de sesión único utilizable.** Los pods actualizados rechazan `clearPassword` cuando la única conexión de inicio de sesión único válida para la identidad está deshabilitada o carece de un documento de descubrimiento aprobado. Durante una actualización gradual, los pods anteriores aún pueden quitar la contraseña si esa conexión está habilitada pero carece de aprobación, lo que deja a la identidad sin forma de iniciar sesión. Comprueba que la conexión vinculada puede iniciar una sesión antes de quitar la contraseña durante la actualización.
- **Las reducciones de acceso combinadas siguen la misma regla que los cambios de ámbito.** Si el conjunto de roles se mantiene, `setMemberAccess` puede conservar o reducir el ámbito del miembro con las mismas reglas que `setMemberScope`. Cambiar el conjunto de roles sigue requiriendo permiso para asignar los roles solicitados. Ampliar el ámbito mientras se conserva un permiso delegado de confirmación de alarmas sigue requiriendo `alarm:write` y `role:write`.
- **Métrica de la reautenticación con segundo factor.** Si una reautenticación se detiene porque la sesión terminó antes de comprobar el código, ahora cuenta en `credential_checks_total` con el resultado `error`. Antes contaba como `success`.

## zh-CN

- **移除密码现在要求有可用的单点登录连接。** 如果身份唯一符合条件的单点登录连接已禁用或没有获批的发现文档，更新后的 Pod 会拒绝 `clearPassword`。滚动升级期间，如果该连接已启用但未获批准，旧版 Pod 仍可能移除密码，导致该身份无法登录。请在升级期间移除密码前，确认关联的连接可以发起登录。
- **组合变更缩小成员访问范围时遵循与单独变更范围相同的规则。** 如果角色集合不变，`setMemberAccess` 可以按照与 `setMemberScope` 相同的规则保持或缩小成员的访问范围。更改角色集合仍需要分配所请求角色的权限。在保留委托告警确认权限的情况下扩大访问范围，仍然需要 `alarm:write` 和 `role:write`。
- **第二因素重新验证的指标。** 如果登录会话在检查代码之前就已结束，导致重新验证中止，这次检查现在计入 `credential_checks_total`，结果为 `error`。以前计为 `success`。
