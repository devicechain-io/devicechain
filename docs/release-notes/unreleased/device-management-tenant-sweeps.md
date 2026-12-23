---
section: whats-new
---

## en

- **Alarm classification and proposal expiry.** These background jobs continue for other tenants when one tenant's update fails. Device Management uses the database clock to prevent a replica with a fast clock from expiring alarm proposals early.

## es

- **Clasificación de alarmas y vencimiento de propuestas.** Si falla una actualización para un inquilino, estas tareas en segundo plano siguen procesando a los demás. Device Management usa el reloj de la base de datos para evitar que una réplica con el reloj adelantado venza las propuestas de alarma antes de tiempo.

## zh-CN

- **告警分类和提案到期。** 单个租户的更新失败后，其他租户的后台任务仍可继续。设备管理使用数据库时钟判断告警提案是否到期，避免副本时钟过快导致提案提前到期。
