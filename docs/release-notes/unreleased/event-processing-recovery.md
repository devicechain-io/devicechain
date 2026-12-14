---
section: whats-new
---

## en

- **Event processing resumes after a stream reset.** If rebuilding the consumer fails after a stream is recreated, the next leader retries so new events can trigger rules without waiting for the stream to reach its old position. A leader that loses its lease while publishing the last detection leaves the checkpoint for its successor.

## es

- **El procesamiento de eventos se reanuda tras reiniciar el flujo.** Si falla la reconstrucción del consumidor tras volver a crear el flujo, el siguiente líder lo reintenta para que los eventos nuevos puedan activar reglas sin esperar a que el flujo alcance su posición anterior. Si el líder pierde su concesión al publicar la última detección, deja el punto de control en manos de su sucesor.

## zh-CN

- **事件流重置后可恢复事件处理。** 如果重新创建事件流后未能重建消费者，下一任主节点会重试。新事件无需等到事件流达到原来的序列号即可触发规则。如果主节点在发布最后一条检测结果时失去租约，将由下一任主节点写入检查点。
