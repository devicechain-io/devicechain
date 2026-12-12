---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Bulk facet changes reject invalid inputs before creating an operation.** Pass facet keys without leading or trailing whitespace and write large LONG values as plain signed 64-bit integers. Values containing a literal NUL and JSON numbers outside the finite double-precision range are refused. During a rolling upgrade, `dcctl bulk-change status` reports the server-applied count when available and flags facet evidence counts that require an upgraded endpoint.

## es

- **Los cambios masivos de facetas rechazan las entradas no válidas antes de crear una operación.** Usa claves de faceta sin espacios en blanco al principio ni al final, y escribe los valores LONG grandes como enteros de 64 bits con signo. Se rechazan los valores que contienen un carácter NUL literal y los números JSON fuera del intervalo finito de doble precisión. Durante una actualización gradual, `dcctl bulk-change status` muestra el recuento de escrituras aplicadas por el servidor cuando está disponible e indica cuándo los recuentos de evidencias de facetas requieren un punto de conexión actualizado.

## zh-CN

- **批量分面变更会在创建操作之前拒绝无效输入。** 分面键的首尾不得包含空白字符，较大的 LONG 值应直接写成有符号 64 位整数。包含实际 NUL 字符的值以及超出双精度有限范围的 JSON 数字都会被拒绝。在滚动升级期间，`dcctl bulk-change status` 会在计数可用时显示服务器已应用的数量，并在查看分面证据计数需要已升级端点时给出提示。
