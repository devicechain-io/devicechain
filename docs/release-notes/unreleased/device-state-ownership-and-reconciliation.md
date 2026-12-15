---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Device state after a transfer.** If an ownership change arrives before the first device report, a delayed report can no longer give the former customer access to live state, readings or location. A device that has only an ownership record stays hidden from both older and newer readers until its first report arrives. During a rolling upgrade, an older pod may still miss an ownership change or fail to process a report against such a record, so finish the device-state rollout before relying on this protection. Device state also keeps the affected page of records intact when a reconciliation lookup returns an unexpected or duplicate device token.

## es

- **Estado del dispositivo después de una transferencia.** Si el cambio de propietario llega antes del primer informe del dispositivo, un informe retrasado ya no puede devolver al cliente anterior el acceso al estado actual, las lecturas ni la ubicación. Un dispositivo que solo tiene un registro de propiedad permanece oculto tanto para los lectores anteriores como para los nuevos hasta que llega su primer informe. Durante una actualización gradual, un pod anterior puede seguir omitiendo un cambio de propietario o no procesar un informe frente a un registro así; por ello, termine el despliegue de device-state antes de confiar en esta protección. El servicio también conserva los registros de la página afectada si una consulta de conciliación devuelve un token de dispositivo inesperado o duplicado.

## zh-CN

- **设备转让后的状态。** 如果所有权变更通知先于设备的首次上报到达，延迟到达的上报将不会让原客户重新获得查看设备实时状态、读数或位置的权限。仅有所有权记录的设备在首次上报到达之前，对新旧版本的读取方都保持隐藏。滚动升级期间，旧版 Pod 仍可能遗漏所有权变更，或无法针对此类记录处理上报，因此请先完成 device-state 的滚动升级，再依赖这一保护。如果核对设备时查询结果中出现未请求或重复的设备令牌，设备状态服务也会保留受影响页面中的所有记录。

