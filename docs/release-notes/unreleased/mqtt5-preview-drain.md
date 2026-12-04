---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Size and drain the MQTT 5 Preview queues.** `mqtt5Preview.queues.maxBytes` and `mqtt5Preview.queues.maxMessages` set each queue's cap. To turn the Preview off while its queues still hold uplinks, set `mqtt5Preview.enabled: false` with `mqtt5Preview.drain: true`. event-sources keeps handing off the queued uplinks, and the `devicechain_event_sources_mqtt5_preview_queue_backlog` gauge reaches `0` when they are all delivered. See the [MQTT 5 Preview guide](../reference/mqtt5-preview.md).

## es

- **Tamaño y vaciado de las colas de la vista previa de MQTT 5.** `mqtt5Preview.queues.maxBytes` y `mqtt5Preview.queues.maxMessages` fijan el límite de cada cola. Para desactivar la vista previa cuando sus colas aún contienen publicaciones ascendentes, establece `mqtt5Preview.enabled: false` con `mqtt5Preview.drain: true`. event-sources sigue entregando las publicaciones en cola, y el indicador `devicechain_event_sources_mqtt5_preview_queue_backlog` llega a `0` cuando se han entregado todas. Consulta la [guía de MQTT 5 en vista previa](../reference/mqtt5-preview.md).

## zh-CN

- **设置并清空 MQTT 5 预览版队列。** `mqtt5Preview.queues.maxBytes` 和 `mqtt5Preview.queues.maxMessages` 用于设置每个队列的上限。如需在队列仍有上行消息时关闭预览版，请设置 `mqtt5Preview.enabled: false` 并同时设置 `mqtt5Preview.drain: true`。event-sources 会继续交接队列中的上行消息；全部交接完成后，`devicechain_event_sources_mqtt5_preview_queue_backlog` 指标会降为 `0`。请参阅 [MQTT 5 预览版指南](../reference/mqtt5-preview.md)。
