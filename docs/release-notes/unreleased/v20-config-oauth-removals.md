---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
order: 20
---

## en

- **Update OAuth clients before enforcing scopes on v1.18.** In v2.0, `/oauth/token` returns `invalid_scope` when a `client_credentials` request names a `resource` and its `scope` is missing or blank. Send an explicit scope such as `read-only`. If the client needs an unbound write token, omit `resource`. Once clients are updated, run v1.18 `dcctl upgrade` with `functionalAreas.user-management.unscopedClientCredentials: enforce` in your values file. Wait for all identity service replicas to finish the rollout, including when you upgrade directly with Helm. In v2.0, `observe` logs a warning at startup and requests that name a resource without a scope are still rejected.

## es

- **Actualiza los clientes OAuth antes de exigir ámbitos en v1.18.** En v2.0, `/oauth/token` devuelve `invalid_scope` si una solicitud `client_credentials` indica un `resource` y el campo `scope` falta o está vacío. Envía un ámbito explícito, como `read-only`. Si el cliente necesita un token de escritura sin asociar a un recurso, omite `resource`. Una vez actualizados los clientes, ejecuta `dcctl upgrade` de v1.18 con `functionalAreas.user-management.unscopedClientCredentials: enforce` en el archivo de valores. Espera a que todas las réplicas del servicio de identidad terminen de actualizarse, también si usas Helm directamente. En v2.0, `observe` genera un aviso al arrancar y las solicitudes con un recurso pero sin ámbito se siguen rechazando.

## zh-CN

- **先更新 OAuth 客户端，再在 v1.18 中要求提供作用域。** 在 v2.0 中，如果发往 `/oauth/token` 的 `client_credentials` 请求指定了 `resource`，却未提供 `scope` 或将其留空，服务会返回 `invalid_scope`。请显式传入作用域，例如 `read-only`。如果客户端需要不绑定资源的写入令牌，请省略 `resource`。更新客户端后，在 Helm 值文件中设置 `functionalAreas.user-management.unscopedClientCredentials: enforce`，再运行 v1.18 的 `dcctl upgrade`。即使直接使用 Helm 升级，也要等待身份服务的所有副本完成滚动更新。v2.0 遇到 `observe` 设置时会在启动时记录警告，指定了资源但未提供作用域的请求仍会被拒绝。
