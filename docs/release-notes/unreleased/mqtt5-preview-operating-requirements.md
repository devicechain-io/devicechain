---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **MQTT 5 Preview requirements.** Install or upgrade with `--mqtt-fail-closed` when enabling the Preview. Public exposure also requires verified broker TLS. QoS 1 devices should keep uplinks whose PUBACK was interrupted and resend them after reconnecting. See the [MQTT 5 Preview guide](../reference/mqtt5-preview.md).

## es

- **Requisitos de la vista previa de MQTT 5.** Usa `--mqtt-fail-closed` al instalar o actualizar con la vista previa habilitada. La exposición pública también requiere verificar TLS con el broker. Los dispositivos QoS 1 deben conservar las publicaciones ascendentes sin PUBACK y reenviarlas tras reconectarse. Consulta la [guía de MQTT 5 en vista previa](../reference/mqtt5-preview.md).

## zh-CN

- **MQTT 5 预览版要求。** 启用预览版时，请在安装或升级时使用 `--mqtt-fail-closed`。对外开放还需要验证消息代理的 TLS 证书。QoS 1 设备应保留未收到 PUBACK 的上行消息，并在重新连接后重发。请参阅 [MQTT 5 预览版指南](../reference/mqtt5-preview.md)。
