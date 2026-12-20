---
section: whats-new
---

## en

- Command delivery now tracks MQTT broker sends in SHADOW mode. If a sender stops unexpectedly, or its broker connection is replaced around a failed send, its process ID remains listed as unresolved until something other than that process can confirm the send is over. Claim enforcement remains disabled.

## es

- El servicio de entrega de comandos ahora registra los envíos al intermediario MQTT en modo SHADOW. Si un emisor se detiene de forma inesperada, o si su conexión con el intermediario se reemplaza en torno a un envío fallido, el identificador del proceso queda pendiente de resolución hasta que algo ajeno a ese proceso pueda confirmar que el envío ha terminado. La aplicación de las reglas de control sigue desactivada.

## zh-CN

- 命令投递服务现在会在 SHADOW 模式下跟踪发往 MQTT 代理的命令。如果发送进程意外停止，或其与代理的连接在某次发送失败前后被替换，其进程标识会保留为未解决状态，直到由该进程以外的一方确认这次发送已经结束。控制权声明的强制执行仍处于禁用状态。
