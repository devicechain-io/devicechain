---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Outbound publishing.** A blocked connector lookup now times out before the broker can redeliver the message. The worker sends nothing on that attempt. If the lookup times out on the final attempt, the dispatch goes to the dead-letter list.

## es

- **Publicación saliente.** Si la consulta del conector se bloquea, el tiempo de espera vence antes de que el bróker pueda volver a entregar el mensaje. El servicio no envía nada en ese intento. Si el tiempo se agota en el último intento, el envío pasa a la lista de mensajes fallidos.

## zh-CN

- **出站发布。** 如果连接器查询受阻，查询会在消息代理重新投递消息之前超时。服务在此次尝试中不会发送数据。如果最后一次尝试时查询仍然超时，该消息将进入死信列表。
