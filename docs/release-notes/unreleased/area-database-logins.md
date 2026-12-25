---
section: before-upgrade
---

## en

- **device-management and command-delivery sign in to the database with their own logins.** While the services are stopped, `dcctl upgrade` moves each of the two schemas to a role of its own and gives the service a login that acts as that role. The logins are `<id>_dm-serve` and `<id>_cd-serve`. The instance's login `<id>` can no longer read or write these two schemas, so change any script or report that reads them with it. The two logins take their connections from the instance's existing limit. A new instance starts with the same logins. If you restore a backup taken before this change, `dcctl bootstrap` makes the move before it starts the services.

## es

- **device-management y command-delivery inician sesión en la base de datos con sus propios roles.** Mientras los servicios están detenidos, `dcctl upgrade` pasa cada uno de los dos esquemas a un rol propio y da al servicio un inicio de sesión que actúa como ese rol. Los inicios de sesión son `<id>_dm-serve` y `<id>_cd-serve`. El inicio de sesión de la instancia, `<id>`, ya no puede leer ni escribir estos dos esquemas, así que cambia cualquier script o informe que los lea con él. Los dos toman sus conexiones del límite que ya tenía la instancia. Una instancia nueva empieza con los mismos inicios de sesión. Si restauras una copia de seguridad anterior a este cambio, `dcctl bootstrap` hace el traspaso antes de iniciar los servicios.

## zh-CN

- **device-management 和 command-delivery 使用各自的数据库登录账号。** 在服务停止期间，`dcctl upgrade` 会把这两个 schema 分别移交给各自的角色，并为服务提供以该角色身份运行的登录账号，即 `<id>_dm-serve` 和 `<id>_cd-serve`。实例的登录账号 `<id>` 不再能读写这两个 schema，因此请修改用它读取这些数据的脚本或报表。这两个账号的连接数取自实例原有的上限。新实例从一开始就使用同样的登录账号。如果恢复的是此更改之前的备份，`dcctl bootstrap` 会在启动服务之前完成移交。
