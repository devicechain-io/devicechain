---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Command dispatch receipts.** Command delivery retries audit writes that encounter a tenant's journal capacity lock. Each retry group has its own deadline, and due retries get a turn even when dispatch traffic is continuous. Each process holds up to 64 pending retry groups. It drops excess audit records and counts each one under `queue_full`.

## es

- **Comprobantes de envío de comandos.** El servicio de entrega de comandos reintenta las escrituras de auditoría si hay contención por el bloqueo de capacidad del diario de un inquilino. Cada grupo de reintentos tiene su propio plazo y los reintentos se ejecutan cuando les toca, incluso si el tráfico de envío es continuo. Cada proceso mantiene hasta 64 grupos de reintentos pendientes. Descarta los registros de auditoría que exceden ese límite y cuenta cada uno bajo `queue_full`.

## zh-CN

- **命令下发回执。** 审计记录写入遇到租户的日志容量锁时，命令交付服务会重试。每个重试组都有自己的期限，即使命令下发流量持续不断，到期的重试也会得到执行。每个进程最多保留 64 个待重试组。超出上限的审计记录会被丢弃，并逐条计入 `queue_full`。
