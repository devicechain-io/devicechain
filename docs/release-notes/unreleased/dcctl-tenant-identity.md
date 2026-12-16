---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Tenant deletion status in `dcctl`.** If the server returns an empty `purgeEpoch` for a tenant being deleted, `dcctl tenant-deletion status` now fails instead of reporting a previous tenant’s deletion.

## es

- **Estado de eliminación de inquilinos en `dcctl`.** Si el servidor devuelve un valor vacío de `purgeEpoch` para un inquilino en proceso de eliminación, `dcctl tenant-deletion status` ahora devuelve un error en lugar de mostrar la eliminación de un inquilino anterior.

## zh-CN

- **`dcctl` 租户删除状态。** 如果服务器为正在删除的租户返回空字符串 `purgeEpoch`，`dcctl tenant-deletion status` 现在会报错，避免误报先前租户的删除结果。
