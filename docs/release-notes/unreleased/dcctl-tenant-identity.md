---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Tenant checks in `dcctl`.** Object restore now requires a whole-instance backup (`tenant: "*"`), even with `--force-foreign`. You can still plan a foreign restore. If the server returns an empty `purgeEpoch` for a tenant being deleted, `dcctl tenant-deletion status` now fails instead of reporting a previous tenant’s deletion.

## es

- **Comprobaciones de inquilinos en `dcctl`.** La restauración de objetos ahora requiere una copia de seguridad de toda la instancia (`tenant: "*"`), incluso con `--force-foreign`. Aún se puede planificar una restauración con otra identidad. Si el servidor devuelve un valor vacío de `purgeEpoch` para un inquilino en proceso de eliminación, `dcctl tenant-deletion status` ahora devuelve un error en lugar de mostrar la eliminación de un inquilino anterior.

## zh-CN

- **`dcctl` 租户检查。** 恢复对象现在需要整个实例的备份（`tenant: "*"`），即使指定了 `--force-foreign` 也一样。仍可为身份不匹配的备份生成恢复计划。如果服务器为正在删除的租户返回空字符串 `purgeEpoch`，`dcctl tenant-deletion status` 现在会报错，避免误报先前租户的删除结果。
