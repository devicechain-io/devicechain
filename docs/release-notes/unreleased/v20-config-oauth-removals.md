---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Send an explicit scope with each OAuth resource.** In v2.0, a `client_credentials` request to `/oauth/token` that specifies a `resource` fails with `invalid_scope` if the `scope` is missing or blank. Send a scope such as `read-only`, or omit `resource` if the integration needs an unbound write token. Before starting the v2.0 upgrade, use v1.18 `dcctl upgrade` with `functionalAreas.user-management.unscopedClientCredentials: enforce` in your values overlay. Wait for every user-management replica to finish the v1.18 rollout.

## es

- **Envía un ámbito explícito con cada recurso de OAuth.** En v2.0, una solicitud `client_credentials` a `/oauth/token` que indique un `resource` falla con `invalid_scope` si el `scope` falta o está vacío. Envía un ámbito como `read-only`, u omite `resource` si la integración necesita un token de escritura sin vínculo. Antes de iniciar la actualización a v2.0, ejecuta `dcctl upgrade` de v1.18 con `functionalAreas.user-management.unscopedClientCredentials: enforce` en tu archivo de valores. Espera a que todas las réplicas de user-management completen el despliegue de v1.18.

## zh-CN

- **为每个 OAuth 资源显式提供作用域。** 在 v2.0 中，向 `/oauth/token` 发送的 `client_credentials` 请求如果指定了 `resource`，但缺少 `scope` 或作用域为空，则返回 `invalid_scope`。请提供 `read-only` 等作用域。如果集成需要未绑定的写入令牌，请省略 `resource`。 开始升级到 v2.0 之前，请在取值文件中设置 `functionalAreas.user-management.unscopedClientCredentials: enforce`，运行 v1.18 的 `dcctl upgrade`，并等待所有 user-management 副本完成 v1.18 滚动更新。
