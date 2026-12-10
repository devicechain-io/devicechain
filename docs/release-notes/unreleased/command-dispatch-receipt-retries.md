---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Command dispatch receipts.** Command delivery now retries journal writes when two replicas contend for the same tenant's journal capacity lock, preserving receipts for successful dispatches when the lock clears within the write deadline.

## es

- **Comprobantes de envío de comandos.** El servicio de entrega de comandos vuelve a intentar escribir en el registro cuando dos réplicas compiten por el bloqueo de capacidad del mismo inquilino. Esto conserva los comprobantes de los envíos correctos si el bloqueo se libera dentro del plazo de escritura.

## zh-CN

- **命令下发回执。** 当两个副本争用同一租户的日志容量锁时，命令交付服务会重试写入日志。如果锁在写入期限内释放，成功下发的命令回执就会保留。
