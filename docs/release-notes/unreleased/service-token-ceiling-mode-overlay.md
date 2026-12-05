---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **The service-token ceiling mode can be set with `dcctl --values`.** `functionalAreas.user-management.serviceTokenCeilingMode` (`observe` or `enforce`) is now an operator-tunable value, so `dcctl bootstrap` and `dcctl upgrade` accept it in a values overlay instead of refusing the file. The default stays `observe`.

## es

- **El modo del límite de tokens de servicio se puede fijar con `dcctl --values`.** `functionalAreas.user-management.serviceTokenCeilingMode` (`observe` o `enforce`) es ahora un valor ajustable por el operador, de modo que `dcctl bootstrap` y `dcctl upgrade` lo aceptan en un overlay de valores en lugar de rechazar el archivo. El valor por defecto sigue siendo `observe`.

## zh-CN

- **服务令牌上限模式可以通过 `dcctl --values` 设置。** `functionalAreas.user-management.serviceTokenCeilingMode`（`observe` 或 `enforce`）现在是运维人员可调整的值，`dcctl bootstrap` 和 `dcctl upgrade` 会在 values 覆盖文件中接受它，而不再拒绝该文件。默认值仍为 `observe`。
