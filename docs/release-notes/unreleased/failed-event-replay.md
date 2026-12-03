---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Replay eligible failed events with `dcctl events failed replay`.** After fixing the cause, preview with `--dry-run` or submit a bounded, audited recovery job. Replay requires a post-authentication failure from a direct device whose incarnation still matches the record. An instance operator can enable replay after the v1.12 rolling upgrade finishes.

Broker assertions that carry only a device token receive `BROKER_ASSERTED`. The transitional shared broker login must be retired before enabling replay.

## es

- **Reproduce eventos fallidos aptos con `dcctl events failed replay`.** Después de corregir la causa, usa `--dry-run` para previsualizar o envía un trabajo de recuperación con límites y auditoría. Solo se reproducen fallos posteriores a la autenticación de un dispositivo directo que conserve la misma encarnación. El operador de la instancia puede habilitar la función al terminar la actualización gradual a v1.12.

Las afirmaciones del broker que solo acreditan el token reciben el código `BROKER_ASSERTED`. Retira la cuenta compartida transitoria del broker antes de habilitar la reproducción.

## zh-CN

- **使用 `dcctl events failed replay` 重放符合条件的失败事件。** 修复故障后，可通过 `--dry-run` 预览，或提交受限且可审计的恢复任务。只有直接通过认证且设备实例仍与记录一致的设备事件才符合条件。实例运维人员可在 v1.12 滚动升级完成后启用此功能。

仅包含设备令牌的消息代理断言会收到 `BROKER_ASSERTED`。启用重放前，须停用消息代理的过渡共享账号。
