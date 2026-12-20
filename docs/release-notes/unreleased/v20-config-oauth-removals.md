---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
order: 30
---

## en

- **Enforce OAuth scopes on every instance on v1.18 before running v2.0 `dcctl install`.**
  - Update OAuth clients first. Since v1.2, naming a `resource` with a missing or blank `scope` in a `client_credentials` request has been deprecated. In v2.0, `/oauth/token` rejects it with `invalid_scope`. Send an explicit scope such as `read-only`, or omit `resource` if the client needs an unbound write token.
  - Set `functionalAreas.user-management.unscopedClientCredentials: enforce` in each instance's values file. Apply it with v1.18 `dcctl upgrade`. Wait for every user-management replica to finish rolling out with enforcement enabled. v2.0 `dcctl install` checks the setting on the v1.18 workloads of every declared instance. In v2.0, `observe` logs a startup warning and the scope rule is enforced.
  - In queries for `devicechain_usermanagement_oauth_unscoped_client_credentials_total`, use `verdict="rejected"` in place of `verdict="would_reject"`.

## es

- **Aplica la regla de ámbitos de OAuth en todas las instancias con v1.18 antes de ejecutar `dcctl install` con v2.0.**
  - Actualiza primero los clientes OAuth. Desde v1.2 está obsoleto indicar un `resource` con `scope` vacío o ausente en una solicitud `client_credentials`. En v2.0, `/oauth/token` la rechaza con `invalid_scope`. Envía un ámbito explícito, como `read-only`, u omite `resource` si el cliente necesita un token de escritura sin vincular.
  - Configura `functionalAreas.user-management.unscopedClientCredentials: enforce` en el archivo de valores de cada instancia. Aplícalo con `dcctl upgrade` de v1.18. Espera a que todas las réplicas de user-management terminen el despliegue con la regla activa. `dcctl install` de v2.0 comprueba el ajuste en las cargas de v1.18 de cada instancia declarada. En v2.0, `observe` emite un aviso al arrancar y se aplica la regla de ámbitos.
  - En las consultas de `devicechain_usermanagement_oauth_unscoped_client_credentials_total`, usa `verdict="rejected"` en lugar de `verdict="would_reject"`.

## zh-CN

- **运行 v2.0 的 `dcctl install` 前，在所有 v1.18 实例上强制执行 OAuth 作用域规则。**
  - 先更新 OAuth 客户端。从 v1.2 开始，在 `client_credentials` 请求中指定 `resource` 却省略 `scope` 或留空的用法已弃用。v2.0 的 `/oauth/token` 会拒绝此类请求并返回 `invalid_scope`。请明确指定作用域，例如 `read-only`。如果客户端需要未绑定资源的写入令牌，则省略 `resource`。
  - 在每个实例的 values 文件中设置 `functionalAreas.user-management.unscopedClientCredentials: enforce`，并使用 v1.18 的 `dcctl upgrade` 应用。等待所有 user-management 副本在启用强制执行的情况下完成滚动部署。v2.0 的 `dcctl install` 会检查每个已声明实例的 v1.18 工作负载上的设置。v2.0 中，`observe` 会在启动时记录警告，但作用域规则仍会强制执行。
  - 查询 `devicechain_usermanagement_oauth_unscoped_client_credentials_total` 时，将 `verdict="would_reject"` 改为 `verdict="rejected"`。
