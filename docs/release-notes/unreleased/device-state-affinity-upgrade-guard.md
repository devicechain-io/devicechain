---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Adding device-state during an upgrade.** Keep `projection.deviceAffinity` set to `off` when adding device-state to an existing instance, including an `ingest-only` instance. The affinity bootstrap hook requires device-state to have been provisioned already on upgrades, so an older user-management pod can continue to purge tenants during the rollout.

## es

- **Añadir device-state durante una actualización.** Mantén `projection.deviceAffinity` en `off` al añadir device-state a una instancia existente, incluidas las instancias del perfil `ingest-only`. Durante una actualización, el trabajo de inicialización de afinidad requiere que device-state ya esté aprovisionado para que los pods de una versión anterior de user-management puedan seguir purgando inquilinos durante el despliegue.

## zh-CN

- **在升级期间添加 device-state。** 向现有实例（包括 `ingest-only` 实例）添加 device-state 时，请将 `projection.deviceAffinity` 保持为 `off`。升级时，亲和性初始化钩子要求 device-state 已完成预配，以便旧版 user-management Pod 在滚动更新期间继续清除租户数据。
