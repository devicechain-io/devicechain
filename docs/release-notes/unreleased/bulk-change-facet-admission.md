---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Bulk facet changes reject invalid inputs before creating an operation.** Pass facet keys without leading or trailing whitespace and write large LONG values as plain signed 64-bit integers. Keys or values containing a literal NUL and JSON numbers outside the finite double-precision range are refused. Retrying a create with its original token still finds the operation that token already holds. A facet change does not count against the evidence-open line limits, because the server settles each line as it writes it. During a rolling upgrade, `dcctl bulk-change status` reports the server-applied count when available and flags facet evidence counts that require an upgraded endpoint.

## es

- **Los cambios masivos de facetas rechazan las entradas no válidas antes de crear una operación.** Usa claves de faceta sin espacios en blanco al principio ni al final, y escribe los valores LONG grandes como enteros de 64 bits con signo. Se rechazan las claves o los valores que contienen un carácter NUL literal y los números JSON fuera del intervalo finito de doble precisión. Si reintentas una creación con su token original, se sigue encontrando la operación que ya tiene ese token. Un cambio de facetas no cuenta para los límites de líneas con evidencias abiertas, porque el servidor resuelve cada línea al escribirla. Durante una actualización gradual, `dcctl bulk-change status` muestra el recuento de escrituras aplicadas por el servidor cuando está disponible e indica cuándo los recuentos de evidencias de facetas requieren un punto de conexión actualizado.

## zh-CN

- **批量分面变更会在创建操作之前拒绝无效输入。** 分面键的首尾不得包含空白字符，较大的 LONG 值应直接写成有符号 64 位整数。包含实际 NUL 字符的键或值以及超出双精度有限范围的 JSON 数字都会被拒绝。使用原始令牌重试创建请求时，仍会找到该令牌已对应的操作。分面变更不计入证据未结行数限制，因为服务器在写入每一行时即完成结算。在滚动升级期间，`dcctl bulk-change status` 会在计数可用时显示服务器已应用的数量，并在查看分面证据计数需要已升级端点时给出提示。
