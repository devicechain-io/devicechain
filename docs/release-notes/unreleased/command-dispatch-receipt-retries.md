---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Command dispatch receipts.** Command delivery now retries journal writes when two replicas contend for the same tenant's journal capacity lock, preserving receipts for successful dispatches when the lock clears within the write deadline. Other tenants' records in the same write are written first, so one contended tenant does not hold them up.

## es

- **Comprobantes de envío de comandos.** El servicio de entrega de comandos vuelve a intentar escribir en el registro cuando dos réplicas compiten por el bloqueo de capacidad del mismo inquilino. Esto conserva los comprobantes de los envíos correctos si el bloqueo se libera dentro del plazo de escritura. Los registros de los demás inquilinos en la misma escritura se guardan primero, de modo que un inquilino en disputa no los retrasa.

## zh-CN

- **命令下发回执。** 当两个副本争用同一租户的日志容量锁时，命令交付服务会重试写入日志。如果锁在写入期限内释放，成功下发的命令回执就会保留。同一批写入中其他租户的记录会先写入，因此单个发生争用的租户不会拖慢它们。
