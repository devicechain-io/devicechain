---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Outbound connector tables.** The upgrade adds a frame counter for LoRaWAN acknowledgements, an index for retries and a lease for downlinks confirmed as unsent. A new reference links a connector rename to a specific version.

## es

- **Tablas de conectores salientes.** La actualización añade un contador de tramas para las confirmaciones de LoRaWAN, un índice para los reintentos y una reserva temporal para los mensajes de bajada cuyo envío se descartó antes de la transmisión. Una nueva referencia vincula el cambio de nombre de un conector con una versión concreta.

## zh-CN

- **出站连接器表。** 升级会新增用于记录 LoRaWAN 确认的帧计数器、重试索引，以及用于处理已确认未发出的下行消息的租约。连接器重命名时，还会通过新增的引用字段关联到特定版本。
