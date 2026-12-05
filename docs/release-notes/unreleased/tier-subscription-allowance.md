---
section: before-upgrade
---

## en

{/* Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0 */}

- **GraphQL subscription allowances can now be set per tenant tier.** After all pods are upgraded, set a positive integer `subscriptionsPerTenant` in the tier's settings via the admin GraphQL API. The instance setting `infrastructure.graphql.maxSubscriptionsPerTenant` is deprecated and continues to supply the fallback for tiers without an allowance or when a lookup fails. The built-in fallback is 20,000. Lookup failures are logged and counted in `devicechain_graphql_subscription_allowance_failures_total`. With chart alerts enabled, `GraphQLSubscriptionAdmissionUnshared` warns when replicas admit subscriptions using local counts because the shared occupancy store is unavailable.

## es

- **El límite de suscripciones GraphQL ahora se puede configurar por nivel de inquilino.** Una vez actualizados todos los pods, configura un entero positivo en `subscriptionsPerTenant` dentro de la configuración del nivel mediante la API de administración de GraphQL. La opción de instancia `infrastructure.graphql.maxSubscriptionsPerTenant` está obsoleta y sigue siendo el valor de respaldo si el nivel no tiene un límite configurado o si falla la consulta. El valor de respaldo predeterminado es 20 000. Los fallos de consulta se registran y se cuentan en `devicechain_graphql_subscription_allowance_failures_total`. Si las alertas del chart están activadas, `GraphQLSubscriptionAdmissionUnshared` avisa cuando las réplicas admiten suscripciones con recuentos locales porque el almacén compartido de ocupación no está disponible.

## zh-CN

- **现在可以按租户层级设置 GraphQL 订阅上限。** 所有 Pod 升级后，可通过管理 GraphQL API 在层级设置中将 `subscriptionsPerTenant` 设为正整数。实例设置 `infrastructure.graphql.maxSubscriptionsPerTenant` 已弃用，仍为未设置上限或查询失败的情况提供回退值。内置回退值为 20,000。查询失败会写入日志并计入 `devicechain_graphql_subscription_allowance_failures_total`。启用 Helm Chart 告警后，如果共享占用存储不可用，副本改用本地计数接受订阅时，`GraphQLSubscriptionAdmissionUnshared` 会发出告警。
