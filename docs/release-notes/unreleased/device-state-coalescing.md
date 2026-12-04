---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Optional cross-batch coalescing for live device state.** Set `device-state`'s `projection.coalesceWindowMillis` to a positive value to fold a device's events across batches within one replica and reduce database writes. The default is `0` (disabled).

## es

- **Fusión opcional entre lotes para el estado en vivo de los dispositivos.** Establece `projection.coalesceWindowMillis` de `device-state` en un valor positivo para fusionar eventos de un dispositivo entre lotes de una réplica y reducir las escrituras en la base de datos. El valor por defecto es `0` (desactivado).

## zh-CN

- **实时设备状态支持可选的跨批次合并。** 将 `device-state` 的 `projection.coalesceWindowMillis` 设为正值，即可在单个副本上跨批次合并同一设备的事件，减少数据库写入。默认值为 `0`（禁用）。
