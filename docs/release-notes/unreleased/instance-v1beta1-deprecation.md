---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
order: 50
---

## en

- **Update Instance manifests.** Set `apiVersion: core.devicechain.io/v1`. Kubernetes still accepts `v1beta1` requests in v2.0 and returns a deprecation warning.

## es

- **Actualiza los manifiestos de Instance.** Usa `apiVersion: core.devicechain.io/v1`. En v2.0, Kubernetes todavía acepta solicitudes a `v1beta1`, pero devuelve un aviso de obsolescencia.

## zh-CN

- **更新 Instance 清单。** 请将 API 版本改为 `apiVersion: core.devicechain.io/v1`。在 v2.0 中，Kubernetes 仍接受 `v1beta1` 请求，并返回弃用警告。
