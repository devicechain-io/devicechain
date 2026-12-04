---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **MQTT 5 Preview durable acceptance.** A successful QoS 1 PUBACK now means the uplink is stored in one of three Preview queues, where it stays until an event-sources worker writes it to the platform stream or records a terminal decision. Deleting a worker's reader no longer loses an acknowledged uplink. The handoff is at-least-once. A full queue answers PUBACK `0x97` and keeps the connection open. The listener accepts connections only while those workers are healthy. Preview remains off by default. See the [MQTT 5 Preview guide](../reference/mqtt5-preview.md).

## es

- **Aceptación duradera en la vista previa de MQTT 5.** Un PUBACK de éxito de QoS 1 significa ahora que la publicación ascendente está guardada en una de las tres colas de la vista previa, donde permanece hasta que un proceso de event-sources la escribe en el flujo de la plataforma o registra una decisión definitiva. Eliminar el lector de un proceso ya no pierde una publicación confirmada. La entrega es al menos una vez. Una cola llena responde con PUBACK `0x97` y mantiene la conexión abierta. El listener solo acepta conexiones mientras esos procesos estén operativos. La vista previa sigue desactivada de forma predeterminada. Consulta la [guía de MQTT 5 en vista previa](../reference/mqtt5-preview.md).

## zh-CN

- **MQTT 5 预览版持久接收。** 成功的 QoS 1 PUBACK 现在表示上行消息已存入三个预览版队列之一，并会一直保留，直到 event-sources 工作进程将其写入平台消息流或记录最终处理决定。删除工作进程的读取端不再会丢失已确认的上行消息。交接采用至少一次语义。队列已满时返回 PUBACK `0x97` 并保持连接。只有这些工作进程健康时，监听器才接受连接。预览版仍默认关闭。请参阅 [MQTT 5 预览版指南](../reference/mqtt5-preview.md)。
