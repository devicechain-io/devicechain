---
section: before-upgrade
---

## en

- **Tenant deletion uses its own database login.** `dcctl bootstrap` and `dcctl upgrade` create the login `<id>_tenant-purge` and its Secret `dci-<id>-rdb-tenant-purge`, and give both to user-management alone. The login needs 4 more connections on the relational store for each instance, and the upgrade is refused before it changes anything if the store has no room for them. User-management does not start without the login: if its Secret is deleted, run `dcctl upgrade` to create it again.

## es

- **La eliminación de inquilinos usa su propio inicio de sesión en la base de datos.** `dcctl bootstrap` y `dcctl upgrade` crean el rol `<id>_tenant-purge` y su Secret `dci-<id>-rdb-tenant-purge`, y los entregan solo a user-management. El rol necesita 4 conexiones más en el almacén relacional por cada instancia; si no hay espacio para ellas, la actualización se rechaza antes de cambiar nada. User-management no arranca sin este rol: si se elimina su Secret, ejecuta `dcctl upgrade` para volver a crearlo.

## zh-CN

- **租户删除使用专用的数据库登录账号。** `dcctl bootstrap` 和 `dcctl upgrade` 会创建登录账号 `<id>_tenant-purge` 及其 Secret `dci-<id>-rdb-tenant-purge`，并且只提供给 user-management。每个实例需要在关系型存储上多占用 4 个连接；如果存储没有足够的余量，升级会在做出任何更改之前被拒绝。没有该登录账号，user-management 不会启动：如果其 Secret 被删除，请运行 `dcctl upgrade` 重新创建。
