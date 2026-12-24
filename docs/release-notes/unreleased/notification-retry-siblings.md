---
section: whats-new
---

## en

- **Retries for partially delivered alarm notifications.** Immediate alarm notifications give each destination a turn before retrying failures within the dispatch deadline. Destinations that accepted the page are skipped on retries in that dispatch. If some destinations are still undelivered, a dead letter and a metric identify them. A process crash before acknowledgement, or a dead letter that cannot be written, can repeat a page; a repeated page is better than a lost one.

## es

- **Reintentos de notificaciones de alarma entregadas parcialmente.** Las notificaciones de alarma inmediatas dan un turno a cada destino antes de reintentar los fallos dentro del plazo de envío. Los reintentos de ese envío omiten los destinos que ya aceptaron el aviso. Si quedan destinos pendientes, una carta muerta y una métrica los identifican. Una caída del proceso antes de confirmar el mensaje, o una carta muerta que no se puede escribir, puede repetir un aviso; es mejor repetir un aviso que perderlo.

## zh-CN

- **部分送达的告警通知可重试。** 即时告警通知会先让每个目标获得一次发送机会，再在发送时限内重试失败的目标。同一次发送中，重试会跳过已经接收通知的目标。如果仍有目标未收到通知，死信和指标会标明这些目标。进程在确认消息前崩溃，或死信无法写入，都可能导致重复通知；重复通知好过丢失通知。
