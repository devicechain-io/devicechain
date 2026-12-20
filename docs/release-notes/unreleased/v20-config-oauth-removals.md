---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
order: 30
---

## en

- **Enforce OAuth scopes on every existing instance while it is still on v1.18.**
  - Update OAuth clients first. Since v1.2, naming a `resource` with a missing or blank `scope` in a `client_credentials` request has been deprecated. In v2.0, `/oauth/token` rejects it with `invalid_scope`. Send an explicit scope such as `read-only`, or omit `resource` if the client needs an unbound write token.
  - Set `functionalAreas.user-management.unscopedClientCredentials` to `enforce` in the values you carry forward.
  - For a dcctl installation, apply the values with v1.18 `dcctl upgrade`. Wait for every user-management replica to finish rolling out with enforcement enabled before running v2.0 `dcctl install`, which checks the v1.18 workloads of every declared instance.
  - For an existing Helm installation, run `helm upgrade` on the existing release with the v1.18 chart, v1.18 images and those values. Wait for every user-management replica to finish rolling out with enforcement enabled, then upgrade to the v2.0 chart.
  - In v2.0, `observe` logs a startup warning and the scope rule is enforced.
  - In queries for `devicechain_usermanagement_oauth_unscoped_client_credentials_total`, use `verdict="rejected"` in place of `verdict="would_reject"`.

## es

- **Aplica la regla de ámbitos de OAuth en todas las instancias existentes mientras sigan en v1.18.**
  - Actualiza primero los clientes OAuth. Desde v1.2 está obsoleto indicar un `resource` con `scope` vacío o ausente en una solicitud `client_credentials`. En v2.0, `/oauth/token` la rechaza con `invalid_scope`. Envía un ámbito explícito, como `read-only`, u omite `resource` si el cliente necesita un token de escritura sin vincular.
  - Configura `functionalAreas.user-management.unscopedClientCredentials` como `enforce` en los valores que conservarás para la actualización.
  - Si la instancia se instaló con dcctl, aplica los valores con `dcctl upgrade` de v1.18. Espera a que todas las réplicas de user-management terminen el despliegue con la regla activa antes de ejecutar `dcctl install` de v2.0, que comprueba las cargas de v1.18 de cada instancia declarada.
  - Si la instancia ya se instaló con Helm, ejecuta `helm upgrade` sobre la versión desplegada, con el chart y las imágenes de v1.18 y esos valores. Espera a que todas las réplicas de user-management terminen el despliegue con la regla activa y luego actualiza al chart de v2.0.
  - En v2.0, `observe` emite un aviso al arrancar y se aplica la regla de ámbitos.
  - En las consultas de `devicechain_usermanagement_oauth_unscoped_client_credentials_total`, usa `verdict="rejected"` en lugar de `verdict="would_reject"`.

## zh-CN

- **在所有现有实例仍运行 v1.18 时，启用 OAuth 作用域规则的强制执行。**
  - 先更新 OAuth 客户端。从 v1.2 开始，在 `client_credentials` 请求中指定 `resource` 却省略 `scope` 或留空的用法已弃用。v2.0 的 `/oauth/token` 会拒绝此类请求并返回 `invalid_scope`。请明确指定作用域，例如 `read-only`。如果客户端需要未绑定资源的写入令牌，则省略 `resource`。
  - 在升级时沿用的 values 中，将 `functionalAreas.user-management.unscopedClientCredentials` 设置为 `enforce`。
  - 如果实例通过 dcctl 安装，请使用 v1.18 的 `dcctl upgrade` 应用这些值。等待所有 user-management 副本启用规则并完成滚动部署，再运行 v2.0 的 `dcctl install`。该命令会检查每个已声明实例的 v1.18 工作负载。
  - 如果现有实例通过 Helm 安装，请使用 v1.18 的 chart、v1.18 镜像和这些值，对现有发布运行 `helm upgrade`。等待所有 user-management 副本启用规则并完成滚动部署，再升级到 v2.0 chart。
  - 在 v2.0 中，`observe` 会在启动时记录警告，作用域规则仍会强制执行。
  - 查询 `devicechain_usermanagement_oauth_unscoped_client_credentials_total` 时，将 `verdict="would_reject"` 改为 `verdict="rejected"`。
