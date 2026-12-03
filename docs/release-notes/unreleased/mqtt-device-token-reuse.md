---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Queued MQTT messages and device token reuse.** When a deleted device's token is reused, DeviceChain records queued messages from the previous device with the `PREDECESSOR_INCARNATION` failure reason. The optional device-management setting `resolution.captureClockSkewSeconds` defaults to 5 seconds and accepts whole seconds from 0 to 60. Messages captured within that interval after deletion are also refused to account for clock differences.

## es

- **Mensajes MQTT en cola y reutilización de tokens de dispositivo.** Cuando se reutiliza el token de un dispositivo eliminado, DeviceChain registra los mensajes en cola del dispositivo anterior con el motivo de fallo `PREDECESSOR_INCARNATION`. El ajuste opcional `resolution.captureClockSkewSeconds` de Device Management admite segundos enteros de 0 a 60 y su valor predeterminado es 5. También se rechazan los mensajes capturados dentro de ese intervalo después de la eliminación para tener en cuenta las diferencias entre relojes.

## zh-CN

- **排队的 MQTT 消息与设备令牌复用。** 复用已删除设备的令牌时，DeviceChain 会记录原设备排队的消息，失败原因为 `PREDECESSOR_INCARNATION`。设备管理的可选设置 `resolution.captureClockSkewSeconds` 默认为 5 秒，接受 0 至 60 的整数秒。为容许时钟偏差，删除后在这段时间内捕获的消息也会被拒绝。
