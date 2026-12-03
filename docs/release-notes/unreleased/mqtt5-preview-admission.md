---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **MQTT 5 Preview connection admission.** Preview waits for a compatible device-management responder during an upgrade. When its share of the broker's QoS 1 store fills, its readiness endpoint returns HTTP 503 and it refuses new MQTT 5 connections with Server Unavailable until capacity returns.

## es

- **Admisión de conexiones en la vista previa de MQTT 5.** Durante una actualización, la vista previa espera a un respondedor compatible de gestión de dispositivos. Cuando se llena su parte del almacenamiento QoS 1 del broker, el endpoint de disponibilidad devuelve HTTP 503 y la vista previa rechaza las nuevas conexiones MQTT 5 con el código de servidor no disponible hasta que se libere espacio.

## zh-CN

- **MQTT 5 预览版连接准入。** 升级期间，预览版会等待兼容的设备管理响应方。预览版可用的代理 QoS 1 存储空间耗尽时，就绪端点会返回 HTTP 503，并以“服务器不可用”拒绝新的 MQTT 5 连接，直到存储空间恢复。
