---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

During a rolling upgrade, a command-delivery replica from v1.11 can report `cached plan must not change result type` on the first command batch request that reuses a database statement prepared before the migration. Retry the batch with the same token or send it to an upgraded replica. The token preserves idempotency.

## es

Durante una actualización gradual, una réplica de distribución de comandos de la versión 1.11 puede devolver `cached plan must not change result type` en la primera solicitud de lote de comandos que reutilice una sentencia de base de datos preparada antes de la migración. Reintenta el lote con el mismo token o envíalo a una réplica actualizada. El token conserva la idempotencia.

## zh-CN

滚动升级期间，如果 v1.11 命令下发副本首次在命令批次请求中重用迁移前准备的数据库语句，可能会返回 `cached plan must not change result type`。请使用相同的令牌重试该批次，或将请求发送到已升级的副本。令牌可确保操作的幂等性。
