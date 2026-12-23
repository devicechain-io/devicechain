---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **More reliable historical event rollups.** If the previous database timeout interrupts a timeout change, the service retries the change. Tail refreshes and calculated-metric backfills keep a finite query limit even when less than a millisecond remains.

## es

- **Agregados históricos de eventos más fiables.** Si el límite de tiempo anterior de la base de datos interrumpe un cambio de límite, el servicio vuelve a intentar el cambio. Las actualizaciones de datos históricos y el relleno de métricas calculadas mantienen un límite de tiempo para las consultas aunque quede menos de un milisegundo.

## zh-CN

- **历史事件汇总更加可靠。** 如果数据库会话的原有超时设置中断了超时变更，服务会重试该变更。即使剩余时间不足一毫秒，历史汇总刷新和计算指标回填的查询仍有时间限制。
