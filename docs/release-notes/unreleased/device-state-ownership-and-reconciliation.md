---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Device state after a transfer.** If an ownership change arrives before the first device report, a delayed report can no longer give the former customer access to live state, readings or location. Device state also keeps the affected page of records intact when a reconciliation lookup returns an unexpected or duplicate device token. During a rolling upgrade, pods still on the old version may briefly list a device that has only an ownership record and no report yet.

## es

- **Estado del dispositivo después de una transferencia.** Si el cambio de propietario llega antes del primer informe del dispositivo, un informe retrasado ya no puede devolver al cliente anterior el acceso al estado actual, las lecturas ni la ubicación. El servicio también conserva los registros de la página afectada si una consulta de conciliación devuelve un token de dispositivo inesperado o duplicado. Durante una actualización gradual, los pods de la versión anterior pueden mostrar brevemente un dispositivo que solo tiene un registro de propiedad y aún no ha informado.

## zh-CN

- **设备转让后的状态。** 如果所有权变更通知先于设备的首次上报到达，延迟到达的上报将不会让原客户重新获得查看设备实时状态、读数或位置的权限。如果核对设备时查询结果中出现未请求或重复的设备令牌，设备状态服务也会保留受影响页面中的所有记录。 滚动升级期间，仍运行旧版本的 Pod 可能会短暂列出只有所有权记录、尚未上报数据的设备。

