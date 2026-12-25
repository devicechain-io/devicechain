---
section: whats-new
---

## en

- **Replacing a device's hardware now closes the old unit's work first.** Before the new unit takes over, the platform closes the commands and firmware updates meant for the old one and ends its connection. A replacement that stops part way can be continued by any operator who may change devices. The history says whether everything was closed or an operator confirmed what could not be ruled out; a tenant that does not enforce claims always needs that confirmation. Rules can still combine readings of both units. Replacement needs update-management, so an installation without it cannot replace devices.
- **`DeviceReplaceResult.sessionsEnded`** is new in the GraphQL schema. `false` means the platform could not confirm that the old unit's sessions ended; the result still carries the new unit's one-time credential.

## es

- **Al sustituir el hardware de un dispositivo, ahora se cierra antes el trabajo de la unidad anterior.** Antes de que la unidad nueva tome el relevo, la plataforma cierra los comandos y las actualizaciones de firmware destinados a la anterior y termina su conexión. Cualquier operador que pueda modificar dispositivos puede continuar una sustitución que se detuvo a medias. El historial indica si se cerró todo o si un operador confirmó lo que no se podía descartar; un inquilino que no aplica las reclamaciones (claims) siempre necesita esa confirmación. Las reglas todavía pueden combinar lecturas de ambas unidades. La sustitución necesita update-management, así que una instalación sin él no puede sustituir dispositivos.
- **`DeviceReplaceResult.sessionsEnded`** es nuevo en el esquema de GraphQL. `false` indica que la plataforma no pudo confirmar el cierre de las sesiones de la unidad anterior; el resultado incluye igualmente la credencial de un solo uso de la unidad nueva.

## zh-CN

- **更换设备硬件时，现在会先关闭旧设备的工作。** 在新设备接替之前，平台会关闭发给旧设备的命令和固件更新，并结束其连接。中途停止的更换可以由任何有权修改设备的操作员继续。历史会显示是所有工作均已关闭，还是由操作员确认了无法排除的情况；未强制执行声明（claims）的租户始终需要该确认。规则仍可能同时使用两台设备的读数。更换需要 update-management，因此未安装它的实例无法更换设备。
- **GraphQL 架构新增 `DeviceReplaceResult.sessionsEnded`。** `false` 表示平台无法确认旧设备的会话已结束；结果仍会包含新设备的一次性凭据。
