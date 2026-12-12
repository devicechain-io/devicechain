---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Usage receipt losses.** Inference and outbound connector pods now cap each tenant at half of their pending receipt queue, leaving room for other tenants when writes fall behind. Upgraded pods report losses by `tenant` and `reason` in the new `ai_inference_usage_receipts_lost_by_tenant_total` and `connector_usage_receipts_lost_by_tenant_total` counters. The reason-only counters continue to report totals across tenants.

## es

- **Pérdidas de comprobantes de uso.** Los pods de inferencia y conectores salientes ahora limitan a cada inquilino a la mitad de su cola de comprobantes pendientes, para que haya espacio para otros inquilinos cuando se retrasen las escrituras. Los pods actualizados informan las pérdidas por `tenant` y `reason` en los nuevos contadores `ai_inference_usage_receipts_lost_by_tenant_total` y `connector_usage_receipts_lost_by_tenant_total`. Los contadores por motivo siguen informando los totales de todos los inquilinos.

## zh-CN

- **用量回执丢失。** 推理和出站连接器 Pod 现在将每个租户可占用的待处理回执队列限制为一半，以便在写入积压时为其他租户留出空间。升级后的 Pod 通过新的 `ai_inference_usage_receipts_lost_by_tenant_total` 和 `connector_usage_receipts_lost_by_tenant_total` 计数器按 `tenant` 和 `reason` 报告丢失数量。原有的按原因计数器继续报告所有租户的合计值。
