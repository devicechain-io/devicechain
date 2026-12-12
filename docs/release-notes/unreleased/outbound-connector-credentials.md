---
section: before-upgrade
---

## en

- **Outbound connectors.** Wait until all outbound connector pods have upgraded before changing destinations. Older pods can still send a credential to the wrong destination. After the upgrade, publish destination changes promptly. While a draft and its published version have different credential destinations, delivery retries and may reach the dead-letter queue. Old pods running during the rollout can leave a credential that does not match its destination. If a connector was edited while the rollout was in progress, save it again once the upgrade has finished.

## es

- **Conectores de salida.** Espera a que se actualicen todos los pods de conectores de salida antes de cambiar los destinos. Los pods anteriores aún pueden enviar una credencial al destino equivocado. Tras la actualización, publica cuanto antes los cambios de destino. Si el borrador y la versión publicada tienen destinos de credenciales distintos, se reintenta la entrega y el mensaje puede acabar en la cola de mensajes fallidos. Los pods anteriores que siguen activos durante la actualización pueden dejar una credencial que no corresponde a su destino. Si se editó un conector mientras la actualización estaba en curso, vuelve a guardarlo cuando termine.

## zh-CN

- **出站连接器。** 请等所有出站连接器 Pod 升级完成后再更改目标地址。旧版 Pod 仍可能将凭据发送到错误的目标。升级后，请及时发布目标变更。如果草稿和已发布版本的凭据接收方不同，系统会重试投递，消息最终可能进入死信队列。 升级期间仍在运行的旧版 Pod 可能留下与目标地址不匹配的凭据。如果在升级过程中编辑过某个连接器，请在升级完成后重新保存该连接器。

