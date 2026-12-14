---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Reusing a device token.** A delayed deletion for the previous device no longer clears the replacement’s live state, readings or location when the replacement has a smaller internal ID. During a rolling upgrade, older pods can still apply the deletion until they are replaced.

## es

- **Reutilización de un token de dispositivo.** Si el dispositivo nuevo tiene un identificador interno menor, una notificación tardía de eliminación del dispositivo anterior ya no borra el estado actual, las lecturas ni la ubicación del nuevo. Durante una actualización gradual, los pods de la versión anterior aún pueden aplicar la eliminación hasta que se sustituyan.

## zh-CN

- **重复使用设备令牌。** 即使新设备的内部 ID 较小，延迟到达的旧设备删除通知也不会再清除新设备的实时状态、读数或位置。滚动升级期间，尚未替换的旧版 Pod 仍可能执行此删除操作。
