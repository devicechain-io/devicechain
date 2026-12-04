---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **MQTT 5 Preview requirements.** Install or upgrade with `--mqtt-fail-closed` when enabling the Preview, although the Preview no longer stores its uplinks in that store. Public exposure also requires verified broker TLS. The Preview's three QoS 1 queues reserve broker storage beside the platform streams, and dcctl refuses an upgrade whose broker volume cannot hold both. QoS 1 devices should keep uplinks without a PUBACK and resend them after reconnecting. See the [MQTT 5 Preview guide](../reference/mqtt5-preview.md).

## es

- **Requisitos de la vista previa de MQTT 5.** Usa `--mqtt-fail-closed` al instalar o actualizar con la vista previa habilitada, aunque la vista previa ya no guarda en ese almacén sus publicaciones ascendentes. La exposición pública también requiere verificar TLS con el broker. Las tres colas QoS 1 de la vista previa reservan almacenamiento del broker junto a los flujos de la plataforma, y dcctl rechaza una actualización cuyo volumen del broker no pueda contener ambos. Los dispositivos QoS 1 deben conservar las publicaciones ascendentes sin PUBACK y reenviarlas tras reconectarse. Consulta la [guía de MQTT 5 en vista previa](../reference/mqtt5-preview.md).

## zh-CN

- **MQTT 5 预览版要求。** 启用预览版时，请在安装或升级时使用 `--mqtt-fail-closed`，尽管预览版已不再把上行消息存入该存储。对外开放还需要验证消息代理的 TLS 证书。预览版的三个 QoS 1 队列会与平台消息流一起预留消息代理存储；如果消息代理的卷无法同时容纳两者，dcctl 会拒绝升级。QoS 1 设备应保留未收到 PUBACK 的上行消息，并在重新连接后重发。请参阅 [MQTT 5 预览版指南](../reference/mqtt5-preview.md)。
