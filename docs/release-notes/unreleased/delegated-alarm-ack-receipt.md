---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Delegated acknowledgement receipts.** If you can no longer see even one target alarm, the receipt sets `targetsWithheld` to `true` and returns `null` for `requestId`, `rationale` and `digest`.

## es

- **Comprobantes de reconocimiento delegado.** Si pierdes el acceso a una sola de las alarmas incluidas en la propuesta, el comprobante indica `targetsWithheld=true` y devuelve `null` en `requestId`, `rationale` y `digest`.

## zh-CN

- **委托确认回执。** 只要有一条目标告警对你不再可见，回执中的 `targetsWithheld` 就会设为 `true`，`requestId`、`rationale` 和 `digest` 均返回 `null`。
