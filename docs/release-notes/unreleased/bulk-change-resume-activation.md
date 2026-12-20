---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Resuming snapshot bulk changes during a rollout.** A resume request for a supported snapshot contract now returns `BULK_CHANGES_NOT_ACTIVATED` while activation is closed. An older replica may still return `OPERATION_NEWER_THAN_SERVER` for the same request during a rolling upgrade. Retry once all device-management replicas have converged.

## es

- **Reanudación de cambios masivos sobre instantáneas durante un despliegue.** Una solicitud para reanudar un cambio con un contrato de instantánea compatible ahora devuelve `BULK_CHANGES_NOT_ACTIVATED` mientras la activación esté cerrada. Durante una actualización gradual, una réplica anterior aún puede devolver `OPERATION_NEWER_THAN_SERVER` para la misma solicitud. Vuelve a intentarlo cuando todas las réplicas de device-management hayan convergido.

## zh-CN

- **滚动部署期间恢复基于快照的批量变更。** 在激活条件尚未满足时，恢复受支持的快照契约现在会返回 `BULK_CHANGES_NOT_ACTIVATED`。滚动升级期间，旧版副本仍可能对同一请求返回 `OPERATION_NEWER_THAN_SERVER`。请在所有 device-management 副本收敛后重试。
