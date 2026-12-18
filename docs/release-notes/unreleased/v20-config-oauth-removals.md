---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Remove legacy configuration keys before upgrading.** Delete `infrastructure.metrics.httpPort` and scrape `/metrics` on port 8083. Use the chart's `metrics.enabled` for discovery. Move `infrastructure.nats.auth.calloutIssuerSeed` to the `issuerSeed` entry in the dedicated `dci-<instance>-callout` Secret and keep `infrastructure.nats.auth.calloutIssuerPublic` in the instance document. If the seed is still in the document, use v1.18 `dcctl upgrade` to move it before upgrading to v2.0. Move `maxEventFutureSkewSeconds` from event-processing to `functionalAreas.device-management.config.maxEventFutureSkewSeconds`. Delete `inboundEventBatching` and `maxReadingsPerMessage` from event-sources. There is no batching replacement, and devices must split larger payloads into events of at most 256 readings. Update any values file or externally managed instance Secret that contains these keys.
- **Send an explicit scope with each OAuth resource.** In v2.0, a `client_credentials` request to `/oauth/token` that specifies a `resource` fails with `invalid_scope` if the `scope` is missing or blank. Send a scope such as `read-only`, or omit `resource` if the integration needs an unbound write token.

## es

- **Elimina las claves de configuración antiguas antes de actualizar.** Elimina `infrastructure.metrics.httpPort` y recopila `/metrics` en el puerto 8083. Usa `metrics.enabled` del chart para el descubrimiento. Mueve `infrastructure.nats.auth.calloutIssuerSeed` a la entrada `issuerSeed` del Secret dedicado `dci-<instance>-callout` y conserva `infrastructure.nats.auth.calloutIssuerPublic` en el documento de instancia. Si la semilla aún está en el documento, ejecuta `dcctl upgrade` de v1.18 para moverla antes de actualizar a v2.0. Mueve `maxEventFutureSkewSeconds` de event-processing a `functionalAreas.device-management.config.maxEventFutureSkewSeconds`. Elimina `inboundEventBatching` y `maxReadingsPerMessage` de event-sources. No hay un ajuste de agrupación equivalente. Los dispositivos deben dividir las cargas más grandes en eventos de hasta 256 lecturas. Actualiza los archivos de valores y los Secrets de instancia gestionados externamente que contengan estas claves.
- **Envía un ámbito explícito con cada recurso de OAuth.** En v2.0, una solicitud `client_credentials` a `/oauth/token` que indique un `resource` falla con `invalid_scope` si el `scope` falta o está vacío. Envía un ámbito como `read-only`, u omite `resource` si la integración necesita un token de escritura sin vínculo.

## zh-CN

- **升级前移除旧配置键。** 删除 `infrastructure.metrics.httpPort`，改从 8083 端口抓取 `/metrics`。使用 Chart 的 `metrics.enabled` 进行抓取目标发现。将 `infrastructure.nats.auth.calloutIssuerSeed` 移入专用 Secret `dci-<instance>-callout` 的 `issuerSeed` 条目，并在实例文档中保留 `infrastructure.nats.auth.calloutIssuerPublic`。如果种子仍在文档中，请先运行 v1.18 的 `dcctl upgrade` 来迁移，再升级到 v2.0。将 event-processing 的 `maxEventFutureSkewSeconds` 移至 `functionalAreas.device-management.config.maxEventFutureSkewSeconds`。删除 event-sources 的 `inboundEventBatching` 和 `maxReadingsPerMessage`。批处理没有替代设置，设备应将较大的载荷拆分为每个事件最多 256 条读数。更新仍包含这些键的取值文件或由外部管理的实例 Secret。
- **为每个 OAuth 资源显式提供作用域。** 在 v2.0 中，向 `/oauth/token` 发送的 `client_credentials` 请求如果指定了 `resource`，但缺少 `scope` 或作用域为空，则返回 `invalid_scope`。请提供 `read-only` 等作用域。如果集成需要未绑定的写入令牌，请省略 `resource`。
