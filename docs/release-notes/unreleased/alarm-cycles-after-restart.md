---
section: whats-new
---

## en

- An alarm that cleared and came back while device management was restarting could appear as one long alarm without a new notification. Device management now records two alarms and sends a notification for each. This covers alarms. A reading that itself reaches rule detection late, for example because device management stopped while handling it, is stored but does not raise an alarm on its own.

## es

- Una alarma que se resolvía y volvía a activarse durante el reinicio del servicio de gestión de dispositivos podía aparecer como una sola alarma prolongada sin una nueva notificación. Ahora el servicio registra dos alarmas y envía una notificación por cada una. Esto se refiere a las alarmas. Una lectura que llega tarde a la detección de reglas, por ejemplo porque la gestión de dispositivos se detuvo mientras la procesaba, se almacena, pero no genera una alarma por sí sola.

## zh-CN

- 设备管理服务重启期间，如果告警解除后再次触发，系统可能会将其显示为一次持续的告警，且不再发送新通知。现在系统会分别记录两次告警，并为每次告警发送通知。以上针对的是告警。如果某条读数本身较晚才到达规则检测（例如设备管理在处理它时停止），该读数会被存储，但不会单独触发告警。
