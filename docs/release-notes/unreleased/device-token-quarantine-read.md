---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Read device token quarantine from dcctl.** Use `dcctl device token-quarantine <token>` to read the deletion generation for `recover-token` and the earliest ordinary reuse time when known. GraphQL `TOKEN_QUARANTINED` errors also include the deletion generation when available, alongside the existing `availableAt` retry timestamp.

## es

- **Consulte la cuarentena de un token de dispositivo desde dcctl.** Use `dcctl device token-quarantine <token>` para consultar la generación de eliminación que requiere `recover-token` y, si se conoce, la primera hora en que se permite la reutilización normal. Los errores GraphQL `TOKEN_QUARANTINED` también incluyen la generación de eliminación cuando está disponible, además de la marca de tiempo de reintento `availableAt`.

## zh-CN

- **通过 dcctl 查询设备令牌隔离状态。** 使用 `dcctl device token-quarantine <token>` 查询 `recover-token` 所需的删除代次，以及已知的最早常规重用时间。GraphQL 的 `TOKEN_QUARANTINED` 错误也会在可用时提供删除代次，并继续提供 `availableAt` 重试时间。
