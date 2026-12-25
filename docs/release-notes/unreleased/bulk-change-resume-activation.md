---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Resume snapshot bulk changes during a rollout.** Snapshot execution remains an opt-in Preview. Older replicas can return `OPERATION_NEWER_THAN_SERVER`. If `BULK_CHANGES_NOT_ACTIVATED` reports writer mismatch, enable the Preview on every device-management writer and verify identical image references and runtime image IDs. Retry the same request after 30 seconds of clean census results, typically about 35 seconds with five-second polls.

## es

- **Reanuda los cambios masivos con instantánea durante el despliegue.** La ejecución con instantáneas sigue en versión preliminar y requiere habilitación explícita. Las réplicas antiguas pueden devolver `OPERATION_NEWER_THAN_SERVER`. Si `BULK_CHANGES_NOT_ACTIVATED` indica que los escritores aún no coinciden, habilita la función en todos los escritores de device-management y verifica que coincidan las referencias de imagen y los ID de imagen en ejecución. Repite la misma solicitud tras 30 segundos de comprobaciones correctas del censo, normalmente unos 35 segundos con comprobaciones cada cinco segundos.

## zh-CN

- **在滚动部署期间恢复基于快照的批量变更。** 基于快照执行批量变更仍是需要手动启用的预览功能。旧副本可能返回 `OPERATION_NEWER_THAN_SERVER`。如果 `BULK_CHANGES_NOT_ACTIVATED` 提示写入方不一致，请在所有 device-management 写入方启用预览功能，并确认其镜像引用和实际运行的镜像 ID 均一致。普查连续 30 秒通过后，重新提交同一请求。按每五秒检查一次计算，通常需要约 35 秒。
