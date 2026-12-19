---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Instance `v1beta1` is deprecated starting in v2.0.** Change Instance manifests to `apiVersion: core.devicechain.io/v1`. Kubernetes continues to accept `v1beta1` requests throughout v2.x and returns a deprecation warning. The schemas are identical, and `v1` is the sole storage version.

## es

- **La versión `v1beta1` de Instance está obsoleta desde v2.0.** Cambia los manifiestos de Instance a `apiVersion: core.devicechain.io/v1`. Kubernetes sigue aceptando las solicitudes a `v1beta1` durante toda la serie v2.x y devuelve una advertencia de obsolescencia. Los esquemas son idénticos y `v1` es la única versión de almacenamiento.

## zh-CN

- **Instance `v1beta1` 自 v2.0 起弃用。** 请将 Instance 清单的 API 版本改为 `apiVersion: core.devicechain.io/v1`。在整个 v2.x 系列中，Kubernetes 仍接受 `v1beta1` 请求，并返回弃用警告。两个版本的架构相同，`v1` 是唯一的存储版本。
