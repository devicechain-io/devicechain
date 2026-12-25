---
section: before-upgrade
---

## en

- **Alarm history.** Device Management records new alarm cycles during rolling upgrades. It can recover only the latest cycle still stored for each existing alarm. It skips cleared rows with identical raise and clear times because a resolution may have arrived first. Earlier overwritten cycles cannot be recovered. By default, background cleanup removes cycle history more than 30 days after clearance. It keeps open cycles and leaves the operational alarm unchanged. Set `functionalAreas.device-management.config.alarmCycleRetentionDays` only in a subsequent Helm upgrade once all Device Management pods support the key.

## es

- **Historial de alarmas.** Durante las actualizaciones graduales, Device Management registra los nuevos ciclos de alarma. Solo puede recuperar el último ciclo que aún se conserva de cada alarma. Omite las alarmas resueltas cuyas horas de inicio y resolución coinciden, porque la resolución pudo llegar primero. Los ciclos anteriores sobrescritos no se pueden recuperar. De forma predeterminada, la limpieza en segundo plano elimina el historial de cada ciclo una vez transcurridos más de 30 días desde su resolución. Conserva los ciclos abiertos y deja intacta la alarma operativa. Configure `functionalAreas.device-management.config.alarmCycleRetentionDays` solo en una actualización posterior de Helm, cuando todos los pods de Device Management admitan la clave.

## zh-CN

- **告警历史记录。** 滚动升级期间，设备管理服务会记录新的告警周期。对于已有的告警，只能恢复仍保存在记录中的最近一个周期。如果告警的触发时间和解除时间相同，系统会跳过该记录，因为解除消息可能先到达。已被覆盖的早期周期无法恢复。默认情况下，后台清理任务会删除解除时间已超过 30 天的周期历史记录，保留未解除的周期，并且不会更改当前告警记录。请等所有设备管理 Pod 都支持 `functionalAreas.device-management.config.alarmCycleRetentionDays` 后，再在后续 Helm 升级中设置此项。
