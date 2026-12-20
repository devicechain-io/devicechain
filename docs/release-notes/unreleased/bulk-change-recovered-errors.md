---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Bulk change retries in the Console.** The Console shows the last retryable error and its time, along with a separate count of devices waiting to retry. Each device result shows its own retry status. Rate-limit waits appear as pacing. The device-management GraphQL API adds `BulkChange.lastErrorAt` and `BulkChangeProgress.retrying`.

## es

- **Reintentos de cambios masivos en la consola.** La consola muestra el último error que admite reintento y su hora, además de un recuento separado de dispositivos pendientes de reintento. El resultado de cada dispositivo muestra su estado de reintento. Las esperas por límites de frecuencia se muestran como pausas para regular el ritmo. La API GraphQL de device-management añade `BulkChange.lastErrorAt` y `BulkChangeProgress.retrying`.

## zh-CN

- **在控制台查看批量变更重试。** 控制台显示最近一次可重试的错误及其发生时间，并另行显示等待重试的设备数量。每台设备的结果都显示各自的重试状态。限速等待会显示为节奏调节。device-management 的 GraphQL API 新增 `BulkChange.lastErrorAt` 和 `BulkChangeProgress.retrying`。
