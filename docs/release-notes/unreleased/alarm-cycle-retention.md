---
section: whats-new
order: 300
---

## en

- **Alarm history.** Device Management now records each cycle of an alarm. For alarms from before the upgrade it can recover only the latest stored cycle, and it skips cleared ones with identical raise and clear times. Cycles are removed 30 days after they clear. Change that with `functionalAreas.device-management.config.alarmCycleRetentionDays`. Open cycles and the alarm itself are kept.

## es

- **Historial de alarmas.** Device Management registra ahora cada ciclo de una alarma. De las alarmas anteriores a la actualización solo puede recuperar el último ciclo almacenado, y omite las resueltas cuyas horas de inicio y resolución coinciden. Los ciclos se eliminan 30 días después de resolverse. Puedes cambiarlo con `functionalAreas.device-management.config.alarmCycleRetentionDays`. Los ciclos abiertos y la propia alarma se conservan.

## zh-CN

- **告警历史记录。** 设备管理服务现在会记录告警的每个周期。对于升级之前的告警，只能恢复仍保存的最近一个周期，并会跳过触发时间与解除时间相同的已解除告警。周期会在解除 30 天后删除，可通过 `functionalAreas.device-management.config.alarmCycleRetentionDays` 更改。未解除的周期和告警本身会保留。
