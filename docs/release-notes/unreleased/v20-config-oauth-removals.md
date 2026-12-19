---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
order: 20
---

## en

- **Enforce OAuth scopes on every instance on v1.18 before running v2.0 `dcctl install`.**
  - Update OAuth clients first. Since v1.2, naming a `resource` with a missing or blank `scope` in a `client_credentials` request has been deprecated. In v2.0, `/oauth/token` rejects it with `invalid_scope`. Send an explicit scope such as `read-only`, or omit `resource` if the client needs an unbound write token.
  - Set `functionalAreas.user-management.unscopedClientCredentials: enforce` in each instance's values file. Apply it with v1.18 `dcctl upgrade` or directly with Helm on v1.18. Wait for every identity service replica in the cluster to finish rolling out with enforcement enabled before running v2.0 `dcctl install`. In v2.0, `observe` logs a startup warning and the scope rule is enforced.
  - In queries for `devicechain_usermanagement_oauth_unscoped_client_credentials_total`, use `verdict="rejected"` in place of `verdict="would_reject"`.

## es

- **Exige ámbitos de OAuth en todas las instancias en v1.18 antes de ejecutar `dcctl install` de v2.0.**
  - Actualiza primero los clientes OAuth. Desde v1.2 está obsoleto indicar un `resource` con un `scope` vacío o ausente en una solicitud `client_credentials`. En v2.0, `/oauth/token` la rechaza con `invalid_scope`. Envía un ámbito explícito, como `read-only`, u omite `resource` si el cliente necesita un token de escritura sin vincular a un recurso.
  - Añade `functionalAreas.user-management.unscopedClientCredentials: enforce` al archivo de valores de cada instancia. Aplica el ajuste con `dcctl upgrade` de v1.18 o directamente con Helm en v1.18. Antes de ejecutar `dcctl install` de v2.0, espera a que todas las réplicas del servicio de identidad del clúster se actualicen con la regla activa. En v2.0, `observe` genera un aviso al arrancar y la regla se aplica de todos modos.
  - En las consultas de `devicechain_usermanagement_oauth_unscoped_client_credentials_total`, sustituye `verdict="would_reject"` por `verdict="rejected"`.

## zh-CN

- **运行 v2.0 的 `dcctl install` 前，请在 v1.18 的所有实例上强制检查 OAuth 作用域。**
  - 先更新 OAuth 客户端。自 v1.2 起，`client_credentials` 请求中指定 `resource`、却省略 `scope` 或将其留空的用法已弃用。v2.0 的 `/oauth/token` 会拒绝这类请求并返回 `invalid_scope`。请显式传入作用域，例如 `read-only`。如果客户端需要不绑定资源的写入令牌，请省略 `resource`。
  - 在每个实例的值文件中设置 `functionalAreas.user-management.unscopedClientCredentials: enforce`，再用 v1.18 的 `dcctl upgrade` 应用设置，也可以直接用 Helm 更新 v1.18 实例。等集群中所有身份服务副本都完成滚动更新并启用强制检查后，再运行 v2.0 的 `dcctl install`。v2.0 遇到 `observe` 设置时会在启动时记录警告，并照常强制检查作用域。
  - 查询 `devicechain_usermanagement_oauth_unscoped_client_credentials_total` 时，请将 `verdict="would_reject"` 改为 `verdict="rejected"`。
