---
section: whats-new
---

## en

- **Rolling upgrades.** User management now retries when a placement change holds a database lock for a few seconds. Older pods can keep writing policy revisions while the upgrade checks policy history.

## es

- **Actualizaciones graduales.** El servicio de gestión de usuarios vuelve a intentarlo si un cambio de asignación mantiene un bloqueo en la base de datos durante unos segundos. Los pods de la versión anterior pueden seguir registrando revisiones de políticas mientras se comprueba el historial.

## zh-CN

- **滚动升级。** 当分区分配变更占用数据库锁数秒时，用户管理服务会自动重试。升级期间检查策略历史记录时，旧版本的 Pod 仍可写入策略修订记录。
