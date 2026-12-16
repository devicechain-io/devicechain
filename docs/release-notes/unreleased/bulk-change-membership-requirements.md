---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Static group membership Preview.** Leave `DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED` unset or empty, or set it to `false`, until all device-management pods have upgraded. Only `true` enables it. Any other value prevents startup. Before accepting a new change, the service verifies that the database enforces the device attribute write protocol and that no orphaned device attributes remain.

## es

- **Pertenencia a grupos estáticos en versión preliminar.** Hasta que se actualicen todos los pods de device-management, deja `DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED` sin definir, en blanco o en `false`. Solo `true` activa la función. Cualquier otro valor impide el arranque. Para aceptar un cambio nuevo, el servicio debe comprobar que la base de datos exige el protocolo de escritura de atributos y que no quedan atributos de dispositivo huérfanos.

## zh-CN

- **静态分组成员管理（预览）。** 在所有 device-management Pod 升级完成前，请勿设置 `DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED`，或将其留空或设为 `false`。只有 `true` 能启用该功能，其他值会导致服务无法启动。接受新变更前，服务会确认数据库已强制执行设备属性写入协议，且没有残留的孤立设备属性。
