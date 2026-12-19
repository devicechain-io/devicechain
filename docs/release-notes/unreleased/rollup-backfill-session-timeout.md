---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Event rollup backfill.** Backfill and rollup refreshes no longer leave a changed statement timeout on pooled database connections. This prevents unrelated queries from inheriting the backfill timeout.

## es

- **Relleno histórico de agregados de eventos.** El relleno histórico y la actualización de agregados ya no dejan un tiempo de espera de sentencia modificado en las conexiones del grupo. Así se evita que otras consultas hereden el tiempo de espera del relleno histórico.

## zh-CN

- **事件汇总回填。** 回填和汇总刷新不再将修改后的语句超时设置留在数据库连接池中，避免其他查询继承回填操作的超时时间。
