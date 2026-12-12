---
section: before-upgrade
---

## en

- **Held notifications can arrive during the upgrade.** If you set `escalationSweepSeconds` to a negative value, upgraded pods check once a minute for notifications held during quiet hours or suppression windows and for pending alarm clear notifications. They can send eligible notifications queued before the upgrade. Timed escalations stay off.

## es

- **Las notificaciones retenidas pueden llegar durante la actualización.** Si configuró `escalationSweepSeconds` con un valor negativo, los pods actualizados comprueban cada minuto si hay notificaciones retenidas durante horarios de silencio o ventanas de supresión y avisos pendientes de resolución de alarmas. Pueden enviar las notificaciones que quedaron en cola antes de la actualización si aún corresponde enviarlas. Los escalamientos por tiempo siguen desactivados.

## zh-CN

- **升级期间可能会收到暂缓发送的通知。** 如果将 `escalationSweepSeconds` 设为负数，升级后的 Pod 会每分钟检查一次因静默时段或抑制窗口而暂缓发送的通知，以及待发送的告警解除通知。升级前已排队且仍符合发送条件的通知可能会在升级期间发出。定时升级告警的功能仍处于关闭状态。
