---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Replay eligible failed events with `dcctl events failed replay`.** After fixing the cause, preview with `--dry-run` or submit a bounded, audited recovery job. Replay requires a post-authentication failure from a direct device whose incarnation still matches the record. An instance operator can enable replay after the v1.12 rolling upgrade finishes. Enabling Preview replaces the resolver and event-store pods after their predecessors exit, so expect a brief pause in resolution and persistence. Replay uses the tenant’s live ingest allowance and pauses when contention shedding stops fresh admissions.

Broker assertions that carry only a device token receive `BROKER_ASSERTED`. The transitional shared broker login must be retired before enabling replay. Preview shares a tenant-wide allowance across the configured event-management replicas. A broker lock lifetime below 30 seconds disables replay while device APIs and live ingestion continue. Before upgrading device-management with an external broker, apply the current area grants even if Preview stays off.

## es

- **Reproduce eventos fallidos aptos con `dcctl events failed replay`.** Después de corregir la causa, usa `--dry-run` para previsualizar o envía un trabajo de recuperación con límites y auditoría. Solo se reproducen fallos posteriores a la autenticación de un dispositivo directo que conserve la misma encarnación. El operador de la instancia puede habilitar la función al terminar la actualización gradual a v1.12. Al habilitar la vista previa, los pods de resolución y almacenamiento se reemplazan después de que terminan los anteriores, con una breve pausa en la resolución y la persistencia. La reproducción comparte la cuota de ingesta en directo del inquilino y espera cuando la contención suspende las nuevas admisiones.

Las afirmaciones del broker que solo acreditan el token reciben el código `BROKER_ASSERTED`. Retira la cuenta compartida transitoria del broker antes de habilitar la reproducción. Las réplicas configuradas de event-management comparten la cuota de previsualización de cada inquilino. Si los bloqueos del broker duran menos de 30 segundos, se desactiva la reproducción y siguen funcionando las API de dispositivos y la ingesta en directo. Si usas un broker externo, aplica los permisos vigentes de cada servicio antes de actualizar device-management, aunque la vista previa siga desactivada.

## zh-CN

- **使用 `dcctl events failed replay` 重放符合条件的失败事件。** 修复故障后，可通过 `--dry-run` 预览，或提交受限且可审计的恢复任务。只有直接通过认证且设备实例仍与记录一致的设备事件才符合条件。实例运维人员可在 v1.12 滚动升级完成后启用此功能。启用预览功能时，解析与事件存储 Pod 会在旧 Pod 退出后重新启动，解析与持久化会短暂停顿。重放与实时摄取共享租户的读取配额，并在争用导致新事件暂停接收时等待。

仅包含设备令牌的消息代理断言会收到 `BROKER_ASSERTED`。启用重放前，须停用消息代理的过渡共享账号。已配置的 event-management 副本共享每个租户的预览额度。消息代理的锁有效期少于 30 秒时，重放会停用，设备 API 和实时摄入会继续运行。使用外部消息代理时，请在升级 device-management 前应用最新服务权限，即使预览仍处于关闭状态。
