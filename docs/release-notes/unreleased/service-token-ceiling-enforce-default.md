---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Internal service-token mints are now enforced by default.** `functionalAreas.user-management.serviceTokenCeilingMode` now defaults to `enforce`: user-management refuses a shared-secret service-token request outside its caller's authority ceiling, with wildcard authority, or from an unknown caller, with HTTP 403 `SERVICE_TOKEN_CEILING_VIOLATION` and no token. Every DeviceChain service, v1.12 ones included, stays inside its ceiling, so a stock instance needs nothing for the upgrade. If anything else mints with the instance's shared secret (a modified service, or an area duplicated under another name), check `devicechain_usermanagement_service_token_checks_total{caller,verdict}` on v1.12 first: any increase for `over_ceiling`, `wildcard` or `unknown_caller` is a mint v1.13 refuses. To keep the v1.12 behaviour, set the value to `observe` in your values overlay. An instance that already sets the value explicitly keeps it.

## es

- **Las emisiones internas de tokens de servicio ahora se aplican por defecto.** `functionalAreas.user-management.serviceTokenCeilingMode` tiene ahora el valor predeterminado `enforce`: user-management rechaza una solicitud de token de servicio con el secreto compartido que supera el techo de autoridades de su llamante, que pide la autoridad comodín o que procede de un llamante desconocido, con HTTP 403 `SERVICE_TOKEN_CEILING_VIOLATION` y sin token. Todos los servicios de DeviceChain, incluidos los de v1.12, se mantienen dentro de su techo, así que una instancia estándar no necesita nada para la actualización. Si otra cosa emite tokens con el secreto compartido de la instancia (un servicio modificado o un área duplicada con otro nombre), revise antes `devicechain_usermanagement_service_token_checks_total{caller,verdict}` en v1.12: cualquier aumento de `over_ceiling`, `wildcard` o `unknown_caller` es una emisión que v1.13 rechaza. Para conservar el comportamiento de v1.12, configure el valor como `observe` en su overlay de valores. Una instancia que ya configura el valor explícitamente lo conserva.

## zh-CN

- **内部服务令牌签发现在默认强制执行权限上限。** `functionalAreas.user-management.serviceTokenCeilingMode` 现在默认为 `enforce`：对于超出调用方权限上限、请求通配权限或来自未知调用方的共享密钥服务令牌请求，user-management 会以 HTTP 403 `SERVICE_TOKEN_CEILING_VIOLATION` 拒绝，且不签发令牌。所有 DeviceChain 服务（包括 v1.12 的服务）都在各自的上限之内，因此标准实例升级无需任何准备。如果还有其他组件使用实例的共享密钥签发令牌（修改过的服务，或以其他名称复制的功能区），请先在 v1.12 上检查 `devicechain_usermanagement_service_token_checks_total{caller,verdict}`：`over_ceiling`、`wildcard` 或 `unknown_caller` 的任何增量都是 v1.13 会拒绝的签发请求。如需保留 v1.12 的行为，请在 values 覆盖文件中将该值设为 `observe`。已显式设置该值的实例会保留原有设置。
