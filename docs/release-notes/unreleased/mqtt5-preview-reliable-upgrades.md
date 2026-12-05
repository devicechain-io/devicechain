---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **MQTT 5 Preview reliability during upgrades.** An uncertain QoS 1 append closes the connection without a PUBACK so the device can retry. During an upgrade, the listener waits for the supporting services to roll before accepting connections, and the handoff queues and decision ledger grow to the configured replica count. A reused tenant token preserves the new tenant's uplinks, and drain completes raw uplinks already selected for forwarding. The transitional shared broker login loses stream creation and update permissions while any Preview stream remains.

## es

- **Fiabilidad de la vista previa de MQTT 5 durante las actualizaciones.** Si no se puede confirmar la escritura de una publicación QoS 1, el listener cierra la conexión sin enviar un PUBACK para que el dispositivo pueda reintentarla. Durante una actualización, el listener espera a que se actualicen los servicios de apoyo antes de aceptar conexiones, y las colas de entrega y el registro de decisiones aumentan al número de réplicas configurado. Reutilizar un token de tenant conserva los mensajes ascendentes del nuevo tenant. El vaciado de las colas reenvía los mensajes sin procesar para los que ya se había tomado esa decisión. La cuenta compartida de transición pierde el permiso para crear o modificar streams mientras quede algún stream de la vista previa.

## zh-CN

- **MQTT 5 预览版的升级可靠性。** 如果无法确认 QoS 1 消息是否已写入，监听器会关闭连接且不发送 PUBACK，以便设备重试。升级期间，监听器会等相关服务完成滚动升级后再接受连接，交接队列和决策日志会扩展到配置的副本数。重新使用租户令牌后，新租户的上行消息仍会保留。排空队列时，已决定转发的原始上行消息会继续转发。只要仍有预览版数据流，过渡期使用的共享代理账号便无法创建或更新数据流。
