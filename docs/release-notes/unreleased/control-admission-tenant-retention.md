---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Control admission journal retention.** Each tenant on a shared database shard has its own limit of 100,000 shadow receipts. When a tenant reaches that limit, the journal checks for expired receipts in that tenant’s history before deciding whether to drop new receipts.

## es

- **Retención del registro de admisión de control.** Cada inquilino de un fragmento de base de datos compartido tiene su propio límite de 100.000 registros en modo sombra. Al alcanzar ese límite, el diario busca registros caducados en el historial del inquilino antes de decidir si descarta los nuevos.

## zh-CN

- **控制准入日志保留。** 在共享数据库分片上，每个租户最多可保留 100,000 条影子模式凭据。租户达到上限时，日志会先检查该租户历史记录中是否有已过期的凭据，再决定是否丢弃新凭据。
