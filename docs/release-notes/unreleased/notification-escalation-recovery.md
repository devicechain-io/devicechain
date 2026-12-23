---
section: whats-new
---

## en

- **Escalation recovery.** Another scheduler can recover an interrupted escalation tier, including the final tier. After five interrupted attempts, later tiers wait until the interrupted tier is written to the dead-letter stream. A send that outlasts its reservation can result in a repeated page, as can a scheduler stopping before recording the result.

## es

- **Recuperación del escalamiento.** Otro programador puede recuperar un nivel de escalamiento interrumpido, incluso el último. Después de cinco intentos interrumpidos, los niveles siguientes esperan hasta que se registre el nivel interrumpido en el flujo de mensajes fallidos. El aviso puede repetirse si el envío dura más que su reserva o si el programador se detiene antes de registrar el resultado.

## zh-CN

- **告警升级恢复。** 其他调度器可以接管中断的升级级别，包括最后一级。连续五次尝试中断后，后续级别会等待，直到中断的级别写入死信流。如果发送耗时超过预留期限，或调度器在记录结果前停止，通知可能会重复发送。
