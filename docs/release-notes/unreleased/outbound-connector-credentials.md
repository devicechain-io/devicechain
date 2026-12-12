---
section: before-upgrade
---

## en

- **Outbound connectors.** Wait until all outbound connector pods have upgraded before changing destinations. Older pods can still send a credential to the wrong destination. After the upgrade, publish destination changes promptly. While a draft and its published version have different credential destinations, delivery retries and may reach the dead-letter queue.

## es

- **Conectores de salida.** Espera a que se actualicen todos los pods de conectores de salida antes de cambiar los destinos. Los pods anteriores aún pueden enviar una credencial al destino equivocado. Tras la actualización, publica cuanto antes los cambios de destino. Si el borrador y la versión publicada tienen destinos de credenciales distintos, se reintenta la entrega y el mensaje puede acabar en la cola de mensajes fallidos.

## zh-CN

- **出站连接器。** 请等所有出站连接器 Pod 升级完成后再更改目标地址。旧版 Pod 仍可能将凭据发送到错误的目标。升级后，请及时发布目标变更。如果草稿和已发布版本的凭据接收方不同，系统会重试投递，消息最终可能进入死信队列。
