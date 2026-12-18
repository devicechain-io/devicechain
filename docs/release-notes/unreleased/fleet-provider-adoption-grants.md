---
section: before-upgrade
---

## en

- **Fleet provider database role.** If you pre-created the Helm chart's PostgreSQL login with SELECT-only grants, apply the fleet migrations and the grants in the chart README before upgrading the provider. The role needs them to issue and accept observe-only adoption receipts.

## es

- **Rol de base de datos del proveedor de flota.** Si creó previamente el usuario de PostgreSQL del chart de Helm con permisos limitados a SELECT, aplique las migraciones de flota y los permisos indicados en el README del chart antes de actualizar el proveedor. El rol los necesita para emitir y aceptar comprobantes de adopción en modo de solo observación.

## zh-CN

- **舰队提供程序的数据库角色。** 如果您为 Helm Chart 预先创建的 PostgreSQL 登录角色仅有 SELECT 权限，请在升级提供程序前运行舰队数据库迁移，并按照 Chart 的 README 授予权限。该角色需要这些权限才能签发和接受仅观察模式的接纳凭证。
