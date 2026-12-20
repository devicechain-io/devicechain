---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Resuming snapshot bulk changes during a rollout.** A resume request for a supported snapshot contract returns `BULK_CHANGES_NOT_ACTIVATED` while snapshot starts are inactive. An older replica may return `OPERATION_NEWER_THAN_SERVER` for the same request. Retry after every device-management replica has upgraded and snapshot starts are active.

## es

- **Reanudar cambios masivos con instantánea durante un despliegue.** Una solicitud de reanudación para un contrato de instantánea compatible devuelve `BULK_CHANGES_NOT_ACTIVATED` mientras el inicio de cambios con instantánea siga desactivado. Una réplica antigua puede devolver `OPERATION_NEWER_THAN_SERVER` para la misma solicitud. Vuelve a intentarlo cuando todas las réplicas de device-management se hayan actualizado y el inicio de cambios con instantánea esté activo.

## zh-CN

- **在滚动部署期间恢复基于快照的批量变更。** 基于快照的变更启动功能未启用时，恢复受支持的快照合约会返回 `BULK_CHANGES_NOT_ACTIVATED`。旧副本收到同一请求时可能返回 `OPERATION_NEWER_THAN_SERVER`。请在所有 device-management 副本完成升级且基于快照的变更启动功能启用后重试。
