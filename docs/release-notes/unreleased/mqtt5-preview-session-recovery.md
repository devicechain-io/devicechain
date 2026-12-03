---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **MQTT 5 Preview upgrades briefly disconnect devices.** Kubernetes stops the previous listener before it starts the replacement. Devices should reconnect and resend QoS 1 uplinks whose PUBACK they did not receive. A stalled live downlink session can also disconnect when its receive queue fills.

## es

- **Las actualizaciones de la vista previa de MQTT 5 desconectan brevemente los dispositivos.** Kubernetes detiene el listener anterior antes de iniciar el nuevo. Los dispositivos deben reconectarse y reenviar las publicaciones ascendentes de QoS 1 cuyo PUBACK no hayan recibido. Una sesión con mensajes descendentes en tiempo real también puede desconectarse si se llena su cola de recepción.

## zh-CN

- **升级 MQTT 5 预览版会短暂断开设备连接。** Kubernetes 会先停止旧监听器，再启动新监听器。设备应重新连接，并重发尚未收到 PUBACK 的 QoS 1 上行消息。实时下行会话的接收队列满时，会话也可能断开。
