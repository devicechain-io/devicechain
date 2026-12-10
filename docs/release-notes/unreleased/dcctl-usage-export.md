---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Export daily tenant event usage with `dcctl usage export`.** Choose a UTC date range of up to 366 days and export CSV or JSON for every registered tenant or one exact tenant token. The export includes each tenant’s current tier. A row with `complete=true` has all 24 hourly rollups finalized; an event stored after its hour was finalized is not counted, so the figure is final for the rollup but not a guarantee that every stored event is included. Export billing history before purging a tenant.

## es

- **Exporta el uso diario de eventos por inquilino con `dcctl usage export`.** Elige un intervalo de hasta 366 días en UTC y exporta en CSV o JSON para todos los inquilinos registrados o para un token de inquilino exacto. La exportación incluye el nivel actual de cada inquilino. Una fila con `complete=true` tiene sus 24 acumulados por hora finalizados; un evento almacenado después de que se finalizara su hora no se cuenta, así que la cifra es definitiva para el acumulado pero no garantiza que se incluya cada evento almacenado. Exporta el historial de facturación antes de purgar un inquilino.

## zh-CN

- **使用 `dcctl usage export` 导出租户每日事件用量。** 选择最长 366 天的 UTC 日期范围，将所有已注册租户或与指定令牌完全匹配的单个租户的用量导出为 CSV 或 JSON。导出结果包含各租户当前的套餐等级。`complete=true` 的记录表示其 24 个小时汇总均已定稿；在某小时定稿之后才存储的事件不会被计入，因此该数字对汇总而言是最终值，但不保证包含每一个已存储的事件。请在清除租户前导出计费历史。
