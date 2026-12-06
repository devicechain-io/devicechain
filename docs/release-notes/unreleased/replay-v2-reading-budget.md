---
section: whats-new
---

## en

- **Failed-event replay groundwork (Preview, not yet active).** This release ships the groundwork for a reworked failed-event replay: a per-tenant reading budget shared by live ingest and replay, held in the event-management database, and a separately authenticated connection that ingest services use to draw on it. It is dormant. Nothing in this release can turn it on: every activation request is refused, ingest keeps its existing rate limits, and failed-event replay stays unavailable as it was in v1.12. The upgrade adds empty event-management tables for the budget; no configuration change is needed.

## es

- **Bases de la repetición de eventos fallidos (versión preliminar, aún no activa).** Esta versión incluye las bases de una repetición de eventos fallidos rediseñada: un presupuesto de lecturas por inquilino, compartido entre la ingesta en vivo y la repetición y guardado en la base de datos de event-management, y una conexión autenticada por separado que los servicios de ingesta usan para consumirlo. Está inactiva. Nada en esta versión puede activarla: se rechaza toda solicitud de activación, la ingesta mantiene sus límites de tasa actuales y la repetición de eventos fallidos sigue sin estar disponible, igual que en v1.12. La actualización añade tablas vacías de event-management para el presupuesto; no se necesita ningún cambio de configuración.

## zh-CN

- **失败事件重放的基础设施（预览版，尚未启用）。** 本版本为重新设计的失败事件重放提供基础设施：一个按租户划分、由实时接入与重放共享的读数预算（保存在 event-management 数据库中），以及接入服务用于使用该预算的独立认证连接。该功能处于休眠状态，本版本中没有任何方式可以启用它：所有激活请求都会被拒绝，接入继续沿用现有的速率限制，失败事件重放与 v1.12 一样仍不可用。升级会为该预算新增空的 event-management 数据表，无需更改任何配置。
