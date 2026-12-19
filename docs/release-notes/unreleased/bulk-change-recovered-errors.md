---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Bulk change retries in the Console.** The Console shows the last retryable error and its time separately from how many lines are retrying. Each line shows its own retry status. The Console shows rate-limit waits as pacing. The device management GraphQL API adds `BulkChange.lastErrorAt` and `BulkChangeProgress.retrying`.

## es

- **Reintentos de cambios masivos en la consola.** La consola muestra el último error reintentable y su hora por separado del número de líneas en reintento. Cada línea muestra su propio estado de reintento. La consola distingue las esperas por el límite de frecuencia. La API GraphQL de gestión de dispositivos incorpora `BulkChange.lastErrorAt` y `BulkChangeProgress.retrying`.

## zh-CN

- **在控制台查看批量变更的重试情况。** 控制台会分别显示最近一次可重试错误及其发生时间，以及正在重试的行数。每行显示各自的重试状态。因限速而等待时，控制台会单独标明。设备管理 GraphQL API 新增 `BulkChange.lastErrorAt` 和 `BulkChangeProgress.retrying`。
