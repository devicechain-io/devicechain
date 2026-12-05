---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Service-token ceiling mode.** If a dcctl values overlay includes `functionalAreas.user-management.serviceTokenCeilingMode`, set it explicitly to `observe` or `enforce`. An empty or `null` value now stops the command before it can change the instance.

## es

- **Modo de los límites de tokens de servicio.** Si un archivo de valores de dcctl incluye `functionalAreas.user-management.serviceTokenCeilingMode`, configúrelo explícitamente como `observe` o `enforce`. Un valor vacío o `null` ahora detiene el comando antes de que pueda modificar la instancia.

## zh-CN

- **服务令牌权限上限模式。** 如果 dcctl 的覆盖值文件包含 `functionalAreas.user-management.serviceTokenCeilingMode`，请将其显式设置为 `observe` 或 `enforce`。空值或 `null` 现在会使命令在修改实例前停止。
