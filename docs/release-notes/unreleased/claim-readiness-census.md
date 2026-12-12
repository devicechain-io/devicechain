---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Helm writer census.** `claimReadinessCensus.enabled` defaults to `false`. If you enable it, Helm creates a dedicated ServiceAccount, `dc-<instance.id>-claim-readiness`, for user-management and grants it permission to list pods in the instance namespace. When the chart also creates the shared ServiceAccount, choose a different `serviceAccount.name`. Remove any `DC_CLAIM_READINESS_CONFIG_SECRET` entry from `functionalAreas.user-management.extraEnv` before enabling the census. Helm sets that variable to the instance config Secret name and refuses an override.

## es

- **Censo de procesos de escritura en Helm.** El valor predeterminado de `claimReadinessCensus.enabled` es `false`. Si lo activa, Helm crea una ServiceAccount exclusiva para user-management, `dc-<instance.id>-claim-readiness`, y le concede permiso para listar los pods del espacio de nombres de la instancia. Si el chart también crea la ServiceAccount compartida, elija un `serviceAccount.name` distinto. Antes de activar el censo, elimine cualquier entrada `DC_CLAIM_READINESS_CONFIG_SECRET` de `functionalAreas.user-management.extraEnv`. Helm asigna a esa variable el nombre del Secret de configuración de la instancia y rechaza cualquier intento de sobrescribirla.

## zh-CN

- **Helm 写入进程清点。** `claimReadinessCensus.enabled` 默认为 `false`。启用后，Helm 会为 user-management 创建专用 ServiceAccount `dc-<instance.id>-claim-readiness`，并授予它列出实例命名空间中 Pod 的权限。如果 chart 还会创建共享 ServiceAccount，请为 `serviceAccount.name` 选择不同的名称。启用清点前，请从 `functionalAreas.user-management.extraEnv` 中删除 `DC_CLAIM_READINESS_CONFIG_SECRET` 条目（如果存在）。Helm 会将该变量设为实例配置 Secret 的名称，并拒绝覆盖该值。
