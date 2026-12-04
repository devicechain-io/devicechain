---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Opt-in enforcement for internal service-token mints.** `functionalAreas.user-management.serviceTokenCeilingMode` defaults to `observe`, which keeps issuing tokens and counting verdicts. Before switching to `enforce`, watch `devicechain_usermanagement_service_token_checks_total{caller,verdict}` on each user-management replica during GKE traffic and the v1.11-to-v1.12 upgrade drill. Verify an increase in `within_ceiling` for every caller and investigate any `over_ceiling`, `wildcard`, or `unknown_caller` increase. Enable enforcement once that evidence confirms legitimate callers are within their ceilings and all serving mint replicas run v1.12. Enforcement rejects these non-within requests with HTTP 403 and `SERVICE_TOKEN_CEILING_VIOLATION`.

## es

- **Aplicación opcional del techo en la emisión interna de tokens de servicio.** `functionalAreas.user-management.serviceTokenCeilingMode` tiene el valor predeterminado `observe`, que mantiene la emisión de tokens y el recuento de veredictos. Antes de cambiar a `enforce`, vigila `devicechain_usermanagement_service_token_checks_total{caller,verdict}` en cada réplica de user-management durante el tráfico en GKE y el simulacro de actualización de v1.11 a v1.12. Verifica un aumento de `within_ceiling` para cada llamante e investiga cualquier aumento de `over_ceiling`, `wildcard` o `unknown_caller`. Activa la aplicación del techo cuando las pruebas confirmen que los llamantes legítimos respetan sus techos y todas las réplicas que emiten tokens ejecuten v1.12. El modo obligatorio rechaza esas solicitudes con HTTP 403 y `SERVICE_TOKEN_CEILING_VIOLATION`.

## zh-CN

- **可选择对内部服务令牌签发强制执行权限上限。** `functionalAreas.user-management.serviceTokenCeilingMode` 默认为 `observe`，继续签发令牌并统计判定结果。切换到 `enforce` 前，在 GKE 流量观测和 v1.11 到 v1.12 升级演练期间，监测每个 user-management 副本的 `devicechain_usermanagement_service_token_checks_total{caller,verdict}`。确认每个调用方的 `within_ceiling` 计数都有增加，并排查 `over_ceiling`、`wildcard` 或 `unknown_caller` 的任何增量。证据表明合法调用方均未超限，且所有提供签发服务的副本均已运行 v1.12 后，再启用强制模式。该模式会拒绝未通过权限上限检查的请求，返回 HTTP 403 和 `SERVICE_TOKEN_CEILING_VIOLATION`。
