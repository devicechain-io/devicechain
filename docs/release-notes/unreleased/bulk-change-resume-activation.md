---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Resuming snapshot bulk changes during a rollout.** Snapshot execution remains an opt-in Preview. An older replica can return `OPERATION_NEWER_THAN_SERVER`. If `BULK_CHANGES_NOT_ACTIVATED` reports that snapshot writers have not converged, wait about 35 seconds after all device-management replicas are running the same build with the Preview enabled, then retry the same request.

## es

- **Reanudar cambios masivos con instantánea durante un despliegue.** La ejecución con instantáneas sigue en versión preliminar y requiere habilitación explícita. Una réplica antigua puede devolver `OPERATION_NEWER_THAN_SERVER`. Si `BULK_CHANGES_NOT_ACTIVATED` indica que las réplicas que escriben los cambios con instantánea aún no han convergido, espera a que todas las réplicas de device-management ejecuten la misma compilación con la función habilitada. Deja pasar unos 35 segundos y vuelve a enviar la misma solicitud.

## zh-CN

- **在滚动部署期间恢复基于快照的批量变更。** 基于快照执行批量变更仍是需要手动启用的预览功能。旧副本可能返回 `OPERATION_NEWER_THAN_SERVER`。如果 `BULK_CHANGES_NOT_ACTIVATED` 提示负责写入快照变更的副本尚未达成一致，请等所有 device-management 副本运行同一构建版本并启用该预览功能，再等待约 35 秒，然后重新提交同一请求。
