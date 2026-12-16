---
section: before-upgrade
---

## en

- **Alarm severity during a rolling upgrade.** Older notification pods can leave an alarm’s severity unverified. When reminders are due, upgraded pods check unverified severities with the alarm service in batches of up to 200 alarms. A successful check updates the stored severity and leaves routing for a later pass. If the lookup fails, normal policy and suppression checks apply using the stored severity. The scheduler retries verification when a reminder is due again. During the rollout, an older pod can route a reminder using an outdated severity or miss a change just before the first notification is recorded. When a hold ends, it can also discard other policies’ held notifications after delivering just one. Schedule the rollout so no quiet period or suppression window ends during it. Wait for all pods to upgrade before changing alarm severities, notification policies or quiet hours.

## es

- **Severidad de las alarmas durante una actualización gradual.** Los pods de notificaciones antiguos pueden dejar la severidad sin verificar. Cuando vence un recordatorio, los pods actualizados consultan al servicio de alarmas las severidades pendientes de verificación en lotes de hasta 200 alarmas. Si la consulta da resultado, actualizan la severidad almacenada y dejan el enrutamiento para una ronda posterior. Si falla, aplican las políticas y reglas de supresión habituales con la severidad almacenada. Se volverá a intentar la verificación cuando venza otro recordatorio. Durante la actualización, un pod antiguo puede enrutar un recordatorio con una severidad desactualizada o perder un cambio justo antes de que se registre la primera notificación. Al terminar una retención, puede descartar las notificaciones retenidas de otras políticas tras entregar una sola. Programa la actualización para que no termine ningún periodo de silencio ni ventana de supresión mientras esté en curso. Espera a que se actualicen todos los pods antes de cambiar las severidades, las políticas de notificación o los horarios de silencio.

## zh-CN

- **滚动升级期间的告警严重级别。** 旧版通知 Pod 写入的告警严重级别可能尚未核实。提醒到期时，新版 Pod 会向告警服务分批核实这些告警的严重级别，每批最多 200 条。核实成功后，系统会更新已存储的严重级别，留待后续调度时再决定提醒的发送对象。若查询失败，系统会按已存储的严重级别照常检查通知策略和抑制规则，等下次提醒到期时再尝试核实。升级期间，旧版 Pod 可能仍按过时的严重级别发送提醒，也可能遗漏首次通知记录前刚发生的级别变化。暂缓期结束时，旧版 Pod 还可能在成功投递一项策略的通知后，丢弃其他策略暂缓发送的通知。请避开静默时段和抑制窗口的结束时间安排升级。等所有 Pod 完成升级后，再修改告警严重级别、通知策略或静默时段。
