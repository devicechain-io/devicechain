---
section: whats-new
order: 111
---

## en

- **An alarm that returns during a restart is a new alarm.** An alarm that cleared and came back while device management was restarting could appear as one long alarm without a new notification. Device management now records two alarms and sends a notification for each. This covers alarms. A reading that itself reaches rule detection late, for example because device management stopped while handling it, is stored but does not raise an alarm on its own.

## es

- **Una alarma que vuelve durante un reinicio es una alarma nueva.** Una alarma que se resolvía y volvía a activarse durante el reinicio del servicio de gestión de dispositivos podía aparecer como una sola alarma prolongada sin una nueva notificación. Ahora el servicio registra dos alarmas y envía una notificación por cada una. Esto se refiere a las alarmas. Una lectura que llega tarde a la detección de reglas, por ejemplo porque el servicio de gestión de dispositivos se detuvo mientras la procesaba, se guarda, pero no genera por sí sola una alarma.

## zh-CN

- **重启期间再次触发的告警是新的告警。** 设备管理服务重启期间，如果告警解除后再次触发，系统可能会将其显示为一次持续的告警，且不再发送新通知。现在系统会分别记录两次告警，并为每次告警发送通知。这仅针对告警。如果读数本身延迟到达规则检测，例如设备管理服务在处理它时停止，则该读数会被存储，但不会单独触发告警。
