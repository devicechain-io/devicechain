---
section: whats-new
---

## en

- **Dead-letter recovery.** If a consumer cannot write a dead letter on the final delivery, the broker’s recorder can file it after recovery while the original message is still retained. This recovers only the failure record. The failed operation still needs separate recovery.

## es

- **Recuperación de cartas muertas.** Si un consumidor no puede escribir una carta muerta en el último intento de entrega, el registrador del bróker puede guardarla tras la recuperación mientras se conserve el mensaje original. Solo se recupera el registro del fallo. La operación fallida requiere una recuperación por separado.

## zh-CN

- **死信恢复。** 如果消费者在最后一次投递时无法写入死信，只要消息代理仍保留原始消息，其记录器就可以在故障恢复后补写死信。此功能仅恢复失败记录。失败的操作仍需单独恢复。
