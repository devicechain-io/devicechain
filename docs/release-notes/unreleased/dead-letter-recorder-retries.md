---
section: whats-new
order: 700
---

## en

- **A dead letter is no longer lost when the database or broker is down.** The notice of an exhausted delivery now waits and is retried until the dead letter is written. If a service cannot write a dead letter on its final delivery, the recorder can file it later while the original message is still kept. This recovers the record of the failure. The failed operation still needs separate recovery. `MaxDeliveryRecordsWaiting` can fire during such an outage and clears once the letters are written.

## es

- **Un mensaje fallido ya no se pierde si la base de datos o el broker están caídos.** El aviso de una entrega agotada espera ahora y se reintenta hasta que se escribe el mensaje fallido. Si un servicio no puede escribirlo en su último intento de entrega, el registrador puede guardarlo después mientras se conserve el mensaje original. Así se recupera el registro del fallo. La operación fallida requiere una recuperación por separado. `MaxDeliveryRecordsWaiting` puede dispararse durante una caída así y se resuelve cuando se escriben los mensajes.

## zh-CN

- **数据库或消息代理不可用时，死信不再丢失。** 投递次数耗尽的通知现在会一直等待并重试，直到死信写入成功。如果服务在最后一次投递时无法写入死信，只要原始消息仍被保留，记录器就可以在之后补写。这只恢复失败的记录，失败的操作仍需单独恢复。此类故障期间 `MaxDeliveryRecordsWaiting` 可能触发，死信写入后即恢复。
