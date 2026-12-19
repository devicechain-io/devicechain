---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Send an explicit scope with each OAuth resource.** In v2.0, a `client_credentials` request to `/oauth/token` that specifies a `resource` fails with `invalid_scope` if the `scope` is missing or blank. Send a scope such as `read-only`, or omit `resource` if the integration needs an unbound write token. Before starting the v2.0 upgrade, use v1.18 `dcctl upgrade` with `functionalAreas.user-management.unscopedClientCredentials: enforce` in your values overlay. Wait for every user-management replica to finish the v1.18 rollout. If you install with Helm directly, `dcctl` does not check this for you; complete the same v1.18 rollout first. A v2.0 pod refuses these requests whatever the setting says, and `observe` only logs a warning.

## es

- **Envía un ámbito explícito con cada recurso de OAuth.** En v2.0, una solicitud `client_credentials` a `/oauth/token` que indique un `resource` falla con `invalid_scope` si el `scope` falta o está vacío. Envía un ámbito como `read-only`, u omite `resource` si la integración necesita un token de escritura sin vínculo. Antes de iniciar la actualización a v2.0, ejecuta `dcctl upgrade` de v1.18 con `functionalAreas.user-management.unscopedClientCredentials: enforce` en tu archivo de valores. Espera a que todas las réplicas de user-management completen el despliegue de v1.18. Si instalas con Helm directamente, `dcctl` no lo comprueba por ti; completa antes el mismo despliegue de v1.18. Un pod de v2.0 rechaza estas solicitudes sea cual sea el ajuste, y `observe` solo registra una advertencia.

## zh-CN

- **为每个 OAuth 资源显式提供作用域。** 在 v2.0 中，向 `/oauth/token` 发送的 `client_credentials` 请求如果指定了 `resource`，但缺少 `scope` 或作用域为空，则返回 `invalid_scope`。请提供 `read-only` 等作用域。如果集成需要未绑定的写入令牌，请省略 `resource`。 开始升级到 v2.0 之前，请在取值文件中设置 `functionalAreas.user-management.unscopedClientCredentials: enforce`，运行 v1.18 的 `dcctl upgrade`，并等待所有 user-management 副本完成 v1.18 滚动更新。 如果直接使用 Helm 安装，`dcctl` 不会为您检查此项；请先完成同样的 v1.18 滚动更新。无论该设置如何，v2.0 的 Pod 都会拒绝这些请求，`observe` 仅记录一条警告。
