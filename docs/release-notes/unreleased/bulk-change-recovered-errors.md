---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Bulk change retries in the Console.** The Console shows when the last retryable error occurred and marks it as recovered once no items are waiting to retry. It shows waits caused by rate limits as pacing. The device management GraphQL API adds `BulkChange.lastErrorAt` and `BulkChangeProgress.retrying`.

## es

- **Reintentos de cambios masivos en la consola.** La consola indica cuándo se produjo el último error que permitía un reintento y lo marca como resuelto cuando ya no queda ningún elemento por reintentar. También distingue las pausas debidas al límite de frecuencia. La API GraphQL de gestión de dispositivos incorpora `BulkChange.lastErrorAt` y `BulkChangeProgress.retrying`.

## zh-CN

- **在控制台查看批量变更的重试情况。** 控制台会显示最近一次可重试错误的发生时间。没有待重试项时，该错误会标为已恢复。因限速而暂停时，控制台会单独标明。设备管理 GraphQL API 新增 `BulkChange.lastErrorAt` 和 `BulkChangeProgress.retrying`。
