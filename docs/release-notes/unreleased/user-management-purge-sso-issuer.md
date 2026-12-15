---
section: before-upgrade
---

## en

- **Check the OAuth issuer before upgrading.** If you set `auth.issuerUrl`, include a hostname or IP address. Omit the port or specify a value from 1 to 65535. User management now rejects invalid values at startup.
- **Tenant deletion.** If another purge pass finds late data, the tenant token stays reserved through the new waiting periods. Wait for the purge to finish before deleting the tenant’s tier.
- **Single sign-on.** Concurrent edits to the same tenant’s group mappings on one connection now replace the entire set. Avoid overlapping edits until all user management pods have upgraded.

## es

- **Revise el emisor de OAuth antes de actualizar.** Si configura `auth.issuerUrl`, incluya un nombre de host o una dirección IP. Omita el puerto o indique un valor entre 1 y 65535. La gestión de usuarios ahora rechaza los valores no válidos al arrancar.
- **Eliminación de inquilinos.** Si otra pasada de purga encuentra datos tardíos, el token del inquilino sigue reservado durante los nuevos plazos de espera. Espere a que termine la purga antes de eliminar el nivel del inquilino.
- **Inicio de sesión único.** Las ediciones simultáneas de las asignaciones de grupos del mismo inquilino en una conexión ahora reemplazan el conjunto completo. Evite las ediciones simultáneas hasta que se hayan actualizado todos los pods de gestión de usuarios.

## zh-CN

- **升级前请检查 OAuth 签发者地址。** 如果设置了 `auth.issuerUrl`，请提供主机名或 IP 地址。端口可以省略，也可以指定为 1 到 65535 之间的数值。用户管理服务现在会在启动时拒绝无效值。
- **删除租户。** 如果另一轮清理发现延迟到达的数据，系统会继续保留租户令牌，直到新的等待期结束。请等清理完成后再删除该租户所属的层级。
- **单点登录。** 在同一连接中并发修改同一租户的组映射时，每次修改现在都会替换整组映射。所有用户管理 Pod 升级完成前，请避免并发修改。
