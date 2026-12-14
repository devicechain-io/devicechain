---
section: whats-new
---

## en

- **Command delivery.** If the transport confirms a dispatch before the broker acknowledgement times out, the command stays `SENT` and can receive the device's response. The timeout no longer triggers a duplicate dispatch or marks the command as undelivered.

## es

- **Entrega de comandos.** Si el transporte confirma el envío antes de que venza el plazo para recibir el acuse del bróker, el comando permanece en estado `SENT` y puede recibir la respuesta del dispositivo. El vencimiento del plazo ya no provoca un envío duplicado ni marca el comando como no entregado.

## zh-CN

- **命令投递。** 如果传输层在等待消息代理确认超时前已确认下发，命令将保持 `SENT` 状态，仍可接收设备的响应。超时不再导致重复下发，也不会将命令标记为未送达。
