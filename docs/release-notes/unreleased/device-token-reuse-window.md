---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Device token reuse and OTA inventory.** The GraphQL field `Device.tokenIncarnationOpenedAt` reports when a device claimed a reused token. Once the rollout fence is raised, queued OTA inventory from a deleted device cannot update its replacement. A quarantined token can be reused early once the platform verifies that the deleted device's backlog has drained. The retention window applies when the fence is down or the drain cannot be verified.

## es

- **Reutilización de tokens de dispositivo e inventario OTA.** El campo de GraphQL `Device.tokenIncarnationOpenedAt` indica cuándo un dispositivo asumió un token reutilizado. Una vez activada la barrera de despliegue, los informes de inventario OTA pendientes de un dispositivo eliminado no pueden actualizar a su reemplazo. Un token en cuarentena puede reutilizarse antes de tiempo si la plataforma comprueba que ya no quedan mensajes pendientes del dispositivo eliminado. Se aplica el plazo de retención mientras la barrera esté desactivada o no se pueda confirmar el vaciado de la cola.

## zh-CN

- **设备令牌重用与 OTA 清单。** GraphQL 字段 `Device.tokenIncarnationOpenedAt` 会报告设备何时取得重用的令牌。启用发布屏障后，已删除设备的排队 OTA 清单无法更新接替它的设备。平台确认已删除设备的积压消息已清空后，即可提前重用隔离中的令牌。发布屏障未启用或无法确认积压已清空时，仍按保留期限处理。
