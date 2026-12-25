---
section: before-upgrade
order: 52
---

## en

- **Leave room for a few more connections.** Tenant deletion now uses a database login of its own, `<id>_tenant-purge`, which needs 4 more connections on the relational store for each instance. `dcctl upgrade` creates it with its Secret `dci-<id>-rdb-tenant-purge`, and refuses before it changes anything if the store has no room. User-management does not start without the login: if the Secret is deleted, run `dcctl upgrade` to create it again. If you limit NATS connections, allow one more for each `command-delivery`, `device-management` and `update-management` pod.

## es

- **Deja margen para algunas conexiones más.** La eliminación de inquilinos usa ahora su propio inicio de sesión en la base de datos, `<id>_tenant-purge`, que necesita 4 conexiones más en el almacén relacional por cada instancia. `dcctl upgrade` lo crea con su Secret `dci-<id>-rdb-tenant-purge` y se niega a continuar, antes de cambiar nada, si no hay espacio. User-management no arranca sin él: si se elimina el Secret, ejecuta `dcctl upgrade` para volver a crearlo. Si limitas las conexiones a NATS, permite una más por cada pod de `command-delivery`, `device-management` y `update-management`.

## zh-CN

- **为新增的少量连接预留余量。** 租户删除现在使用专用的数据库登录账号 `<id>_tenant-purge`，每个实例需要在关系型存储上多占用 4 个连接。`dcctl upgrade` 会创建该账号及其 Secret `dci-<id>-rdb-tenant-purge`；如果存储没有足够的余量，它会在做出任何更改之前拒绝执行。没有该账号，user-management 不会启动：如果 Secret 被删除，请运行 `dcctl upgrade` 重新创建。如果你限制了 NATS 连接数，请为 `command-delivery`、`device-management` 和 `update-management` 的每个 Pod 各多留一个连接。
