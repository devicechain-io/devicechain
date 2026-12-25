---
section: before-upgrade
---

## en

- **device-management and command-delivery sign in to the database with their own logins.** While the services are stopped, `dcctl upgrade` moves each of the two schemas to a role of its own and gives the service a login that acts as that role. The logins are `<id>_dm-serve` and `<id>_cd-serve`. The instance's login `<id>` can no longer read or write these two schemas, so change any script or report that reads them with it. The two logins take their connections from the instance's existing limit. A new instance starts with the same logins. If you restore a backup taken before this change, `dcctl bootstrap` makes the move before it starts the services. To rotate one of the database passwords of these two services, delete only its Secret in the instance namespace and run `dcctl upgrade`. The Secrets are named `dci-<instance>-rdb-<area>-<purpose>`, with `dm` or `cd` and `serve`, `migrate` or `purge`. Rotating a `serve` password restarts that service's pods.

## es

- **device-management y command-delivery usan sus propios inicios de sesión en la base de datos.** Mientras los servicios están detenidos, `dcctl upgrade` pasa cada uno de los dos esquemas a un rol propio y da al servicio un inicio de sesión que actúa como ese rol. Los inicios de sesión son `<id>_dm-serve` y `<id>_cd-serve`. El inicio de sesión de la instancia, `<id>`, ya no puede leer ni escribir estos dos esquemas, así que cambia cualquier script o informe que los lea con él. Los dos toman sus conexiones del límite que ya tenía la instancia. Una instancia nueva empieza con los mismos inicios de sesión. Si restauras una copia de seguridad anterior a este cambio, `dcctl bootstrap` hace el traspaso antes de iniciar los servicios. Para rotar una de las contraseñas de base de datos de estos dos servicios, elimina solo su Secret del espacio de nombres de la instancia y ejecuta `dcctl upgrade`. Los Secrets siguen el patrón `dci-<instance>-rdb-<area>-<purpose>`, con `dm` o `cd` y `serve`, `migrate` o `purge`. Rotar una contraseña `serve` reinicia los pods de ese servicio.

## zh-CN

- **device-management 和 command-delivery 使用各自的数据库登录账号。** 在服务停止期间，`dcctl upgrade` 会把这两个 schema 分别移交给各自的角色，并为服务提供以该角色身份运行的登录账号，即 `<id>_dm-serve` 和 `<id>_cd-serve`。实例的登录账号 `<id>` 不再能读写这两个 schema，因此请修改用它读取这些数据的脚本或报表。这两个账号的连接数取自实例原有的上限。新实例从一开始就使用同样的登录账号。如果恢复的是此更改之前的备份，`dcctl bootstrap` 会在启动服务之前完成移交。要轮换这两个服务的某个数据库密码，请仅删除实例命名空间中对应的 Secret，然后运行 `dcctl upgrade`。Secret 名称格式为 `dci-<instance>-rdb-<area>-<purpose>`，其中区域为 `dm` 或 `cd`，用途为 `serve`、`migrate` 或 `purge`。轮换 `serve` 密码会重启该服务的 Pod。
