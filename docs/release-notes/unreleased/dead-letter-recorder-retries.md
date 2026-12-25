---
section: whats-new
---

## en

- **A dead letter is no longer lost when the database or broker is down at the recorder's last attempt.** The recorder that turns an exhausted delivery into a dead letter now hands the notice to a second consumer without a delivery limit before acknowledging it, so a database or broker outage leaves the notice waiting and retried until the letter is written. The `lost` outcome of `devicechain_<area>_max_delivery_records_total` stays in the metric and new pods no longer raise it. Pods of the previous release keep their old behaviour until they are drained. `MaxDeliveryRecordsWaiting` can now fire during such an outage; it clears once the letters are written.

## es

- **Un mensaje fallido ya no se pierde si la base de datos o el bróker están caídos en el último intento del grabador.** El grabador que convierte una entrega agotada en un mensaje fallido ahora traslada el aviso a un segundo consumidor sin límite de entregas antes de confirmarlo, de modo que una caída de la base de datos o del bróker deja el aviso en espera y se reintenta hasta que el mensaje se escribe. El resultado `lost` de `devicechain_<area>_max_delivery_records_total` se conserva en la métrica y los pods nuevos ya no lo generan. Los pods de la versión anterior mantienen su comportamiento hasta que se drenen. `MaxDeliveryRecordsWaiting` puede dispararse durante una caída así y se resuelve cuando se escriben los mensajes.

## zh-CN

- **记录器最后一次尝试时数据库或消息代理不可用，不再导致死信丢失。** 把耗尽的投递转为死信的记录器，现在会在确认通知之前先把它转交给没有投递次数上限的第二个消费者，因此数据库或消息代理故障时通知会保持等待并不断重试，直到死信写入成功。`devicechain_<area>_max_delivery_records_total` 的 `lost` 结果仍保留在指标中，新 Pod 不再产生它。上一版本的 Pod 在被排空之前保持原有行为。此类故障期间 `MaxDeliveryRecordsWaiting` 可能触发，死信写入后即恢复。
