---
section: before-upgrade
---

## en

- **Alarm notifications.** Wait until all notification-management pods have upgraded before changing quiet hours or saving an enabled policy. A v1.16 pod can send a held notification twice if the policy changes during delivery. Once upgraded, pods respect sends already in progress. When an alarm clears while its first notification is being recorded, recipients now receive the clear message if the policy enables it.

## es

- **Notificaciones de alarmas.** Espera a que se actualicen todos los pods de notification-management antes de editar las horas de silencio o guardar una política habilitada. Un pod de v1.16 puede enviar dos veces una notificación retenida si la política cambia durante el envío. Los pods actualizados respetan los envíos en curso. Si una alarma se resuelve mientras se registra su primera notificación, los destinatarios reciben el aviso de resolución si la política lo permite.

## zh-CN

- **告警通知。** 请等所有 notification-management Pod 升级完成后再修改静默时段或保存已启用的策略。如果策略在投递期间发生变更，v1.16 Pod 可能会重复发送同一条暂缓通知。升级后的 Pod 会识别正在进行的投递。如果在记录首次通知时告警解除，启用了解除通知的策略现在会向原收件人发送解除通知。
