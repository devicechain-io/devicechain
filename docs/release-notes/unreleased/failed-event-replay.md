---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Replay eligible failed events with `dcctl events failed replay`.** After fixing the cause, preview with `--dry-run` or submit a bounded, audited recovery job. Replay requires a post-authentication failure from a direct device whose incarnation still matches the record. An instance operator can enable replay after the v1.12 rolling upgrade finishes.

## es

- **Reproduce eventos fallidos aptos con `dcctl events failed replay`.** Después de corregir la causa, usa `--dry-run` para previsualizar o envía un trabajo de recuperación con límites y auditoría. Solo se reproducen fallos posteriores a la autenticación de un dispositivo directo que conserve la misma encarnación. El operador de la instancia puede habilitar la función al terminar la actualización gradual a v1.12.

## zh-CN

- **使用 `dcctl events failed replay` 重放符合条件的失败事件。** 修复故障后，可通过 `--dry-run` 预览，或提交受限且可审计的恢复任务。只有直接通过认证且设备实例仍与记录一致的设备事件才符合条件。实例运维人员可在 v1.12 滚动升级完成后启用此功能。
