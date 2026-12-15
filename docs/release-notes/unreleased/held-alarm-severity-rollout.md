---
section: before-upgrade
---

## en

- **Alarm severity changes during a rolling upgrade.** While notification pods from the previous release are still running next to upgraded ones, a drop in an alarm's severity that an older pod handles can be missed by the reminder routing of an alarm whose first notification was held for quiet hours. The upgraded service checks the alarm's live severity before it routes a reminder and when it releases a held notification, but it cannot do so while the alarm service is unreachable. To avoid a reminder at the old severity, do not change alarm severities or quiet-hours windows while the upgrade is in progress, and let the rollout finish; reminders then follow the live severity from the next scheduler pass.

## es

- **Cambios de severidad de alarmas durante una actualización progresiva.** Mientras los pods de notificaciones de la versión anterior siguen funcionando junto a los actualizados, una bajada de severidad de una alarma que gestione un pod antiguo puede pasar inadvertida en el enrutamiento de recordatorios de una alarma cuya primera notificación quedó retenida por horas de silencio. El servicio actualizado comprueba la severidad real de la alarma antes de enrutar un recordatorio y al liberar una notificación retenida, pero no puede hacerlo mientras el servicio de alarmas no responde. Para evitar un recordatorio con la severidad antigua, no cambie severidades de alarmas ni ventanas de horas de silencio mientras dure la actualización y deje que termine; después los recordatorios siguen la severidad real desde la siguiente pasada del planificador.

## zh-CN

- **滚动升级期间的告警严重级别变化。** 在上一版本的通知 Pod 与已升级的 Pod 同时运行期间，如果旧 Pod 处理了某个告警严重级别的下降，而该告警的首次通知因静默时段被暂存，则其提醒路由可能漏掉这次下降。升级后的服务会在路由提醒前以及释放暂存通知时核对告警的实时严重级别，但告警服务不可达时无法核对。为避免按旧的严重级别发送提醒，请在升级进行期间不要修改告警严重级别或静默时段，并等待滚动升级完成；此后提醒将从下一轮调度起按实时严重级别发送。
