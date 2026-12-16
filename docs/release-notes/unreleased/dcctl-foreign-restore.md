---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Check the backup identity before restoring objects.** `dcctl restore --plan --force-foreign` still allows a different instance or tenant identity. Even with `--force-foreign`, `--apply --only object-store` now requires a whole-instance backup (`tenant: "*"`) from the target instance. Coverage and loss checks still apply.

## es

- **Comprueba la identidad de la copia antes de restaurar objetos.** `dcctl restore --plan --force-foreign` sigue permitiendo planificar la restauración aunque la identidad de la instancia o del inquilino sea distinta. Incluso con `--force-foreign`, `--apply --only object-store` ahora exige una copia de seguridad de toda la instancia de destino (`tenant: "*"`). Se mantienen las comprobaciones de cobertura y de riesgo de pérdida de datos.

## zh-CN

- **恢复对象前请核对备份身份。** 即使实例或租户身份不匹配，仍可使用 `dcctl restore --plan --force-foreign` 生成恢复计划。现在执行 `--apply --only object-store` 必须使用来自目标实例的整实例备份（`tenant: "*"`），即使指定了 `--force-foreign` 也一样。系统仍会检查备份覆盖范围和数据丢失风险。
