---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Usage receipt metrics.** When deployed, AI inference and outbound connectors record best-effort usage receipts in the background. Each service exposes a count of lost receipts by reason. Receipt flushing has a bounded time budget that it shares across tenants. The services discard receipts queued before a tenant's erasure completed and count them under `tenant_purged`. `dcctl usage export` continues to report event usage.

## es

- **Métricas de comprobantes de uso.** Cuando están desplegados, la inferencia de IA y los conectores de salida registran comprobantes de uso en segundo plano según los recursos disponibles. Cada servicio expone un recuento de comprobantes perdidos por motivo. El guardado de comprobantes tiene un tiempo limitado que se reparte entre los inquilinos. Los servicios descartan los comprobantes puestos en cola antes de que terminara el borrado de un inquilino y los cuentan bajo `tenant_purged`. `dcctl usage export` sigue informando del uso de eventos.

## zh-CN

- **用量回执指标。** 部署后，AI 推理和出站连接器会在后台尽力记录用量回执。每项服务都会按原因提供丢失回执的计数。回执写入有时间预算，由各租户共享。服务会丢弃在租户擦除完成前进入队列的回执，并将其计入 `tenant_purged`。`dcctl usage export` 仍报告事件用量。
