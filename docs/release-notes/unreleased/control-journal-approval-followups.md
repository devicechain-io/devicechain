---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Control journal and self-approval fixes.** Duplicate command receipts leave room for new receipts, and the journal makes one final write attempt when the capacity-lock retry deadline arrives. A confirmed closed session causes self-approval to be refused even when the eligible approver count is unavailable.

## es

- **Correcciones del diario de control y la autoaprobación.** Los comprobantes de comando duplicados dejan espacio para los nuevos, y el diario realiza un último intento de escritura cuando vence el plazo para reintentar el bloqueo de capacidad. Si se confirma que la sesión está cerrada, se rechaza la autoaprobación aunque no esté disponible el recuento de aprobadores elegibles.

## zh-CN

- **控制日志和自我审批修复。** 重复的命令回执会为新回执留出空间，容量锁的重试期限到达时，日志会执行最后一次写入尝试。即使无法获取符合条件的审批人数，只要确认会话已关闭，自我审批就会被拒绝。
