---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Command dispatch receipts.** Command delivery now retries journal writes when two replicas contend for the same tenant's journal capacity lock, preserving receipts for successful dispatches when the lock clears within the write deadline. Each tenant's writes have a deadline of their own and are retried alongside other work, so a contended tenant does not hold up or crowd out other tenants' records.

## es

- **Comprobantes de envío de comandos.** El servicio de entrega de comandos vuelve a intentar escribir en el registro cuando dos réplicas compiten por el bloqueo de capacidad del mismo inquilino. Esto conserva los comprobantes de los envíos correctos si el bloqueo se libera dentro del plazo de escritura. Las escrituras de cada inquilino tienen su propio plazo y se reintentan junto con el resto del trabajo, de modo que un inquilino en disputa no retrasa ni desplaza los registros de los demás.

## zh-CN

- **命令下发回执。** 当两个副本争用同一租户的日志容量锁时，命令交付服务会重试写入日志。如果锁在写入期限内释放，成功下发的命令回执就会保留。每个租户的写入都有各自的期限，并与其他工作交替重试，因此发生争用的租户不会拖慢或挤占其他租户的记录。
