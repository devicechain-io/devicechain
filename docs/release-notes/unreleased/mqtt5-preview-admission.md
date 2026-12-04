---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **MQTT 5 Preview connection admission.** Preview waits for a compatible device-management responder and for upgraded event-sources workers during an upgrade. When one of its three QoS 1 queues has no room for another uplink, its readiness endpoint returns HTTP 503 and it refuses new MQTT 5 connections with Server Unavailable until capacity returns. A connection refused at the last moment still receives its CONNACK.

## es

- **Admisión de conexiones en la vista previa de MQTT 5.** Durante una actualización, la vista previa espera a un respondedor compatible de gestión de dispositivos y a procesos de event-sources actualizados. Cuando una de sus tres colas QoS 1 no tiene espacio para otra publicación ascendente, el endpoint de disponibilidad devuelve HTTP 503 y la vista previa rechaza las nuevas conexiones MQTT 5 con el código de servidor no disponible hasta que se libere espacio. Una conexión rechazada en el último momento también recibe su CONNACK.

## zh-CN

- **MQTT 5 预览版连接准入。** 升级期间，预览版会等待兼容的设备管理响应方和已升级的 event-sources 工作进程。当三个 QoS 1 队列中任一队列没有空间再容纳一条上行消息时，就绪端点会返回 HTTP 503，并以“服务器不可用”拒绝新的 MQTT 5 连接，直到空间恢复。在最后时刻被拒绝的连接也会收到 CONNACK。
