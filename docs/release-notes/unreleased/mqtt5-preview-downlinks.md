---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **MQTT 5 Preview downlinks.** The Preview listener supports No Local and subscription identifiers and forwards request/response properties, including Response Topic, Correlation Data, User Properties, Content Type and Payload Format Indicator. It respects the client's Receive Maximum for QoS 1 and counts messages it drops because they exceed the client's Maximum Packet Size. It also counts drops when the live downlink queue fills while waiting for acknowledgements.

## es

- **Mensajes descendentes de MQTT 5 en vista previa.** El listener admite No Local e identificadores de suscripción y reenvía las propiedades de solicitud y respuesta, incluidos el tema de respuesta, los datos de correlación, las propiedades de usuario, el tipo de contenido y el indicador de formato de carga útil. Respeta el máximo de recepción del cliente para QoS 1 y contabiliza los mensajes que descarta por superar el tamaño máximo de paquete del cliente. También contabiliza los descartes cuando la cola de entrega en tiempo real se llena a la espera de confirmaciones.

## zh-CN

- **MQTT 5 预览版下行消息。** 预览监听器支持 No Local 和订阅标识符，并转发请求和响应属性，包括响应主题、关联数据、用户属性、内容类型和负载格式指示器。它遵守客户端对 QoS 1 设置的接收上限，并统计因超出客户端最大报文大小而丢弃的消息。实时下行队列在等待确认时如果已满，监听器也会统计因此丢弃的消息。
