---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Usage receipt queues and loss metrics.** Inference and outbound connector pods reserve the final 256 pending slots for tenants with no pending receipts. Each pod reports loss metrics for the first 256 tenants with losses and groups subsequent tenants under `tenant="__overflow__"`.

## es

- **Colas de comprobantes de uso y métricas de pérdidas.** Los pods de inferencia y conectores salientes reservan las últimas 256 plazas de la cola para inquilinos sin comprobantes pendientes. Cada pod informa las pérdidas de los primeros 256 inquilinos que las registren y agrupa a los demás bajo `tenant="__overflow__"`.

## zh-CN

- **用量回执队列和丢失指标。** 推理和出站连接器 Pod 将待处理队列的最后 256 个位置留给没有待处理回执的租户。每个 Pod 单独报告最先发生回执丢失的 256 个租户，并将后续租户的丢失计入 `tenant="__overflow__"`。
