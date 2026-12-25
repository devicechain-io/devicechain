---
section: before-upgrade
order: 76
---

## en

- **Prepare for eSIM inventory if your devices report it.** DeviceChain can now record the eSIM of a device: its EID and its profiles. Reports only record inventory and never switch a profile.
  1. If PostgreSQL logs or samples statements, set `log_parameter_max_length = 0` for the device-management database login. Otherwise searches for an exact identifier and inventory writes can be refused.
  2. After the upgrade, grant `device:esim:identifiers:read` to roles that need full EIDs and ICCIDs or exact identifier filters. Others see the last four digits.
  3. Let devices publish `esim.inventory` over MQTT. Reports from before the upgrade must be sent again. An operator with tenant-wide `device:write` and `device:esim:identifiers:read` can enter a device's inventory with `seedDeviceEsim`, which returns `false` if the device has already reported.

## es

- **Prepárate para el inventario de eSIM si tus dispositivos lo informan.** DeviceChain ya puede registrar la eSIM de un dispositivo: su EID y sus perfiles. Los informes solo registran inventario y nunca cambian de perfil.
  1. Si PostgreSQL registra o muestrea sentencias, establece `log_parameter_max_length = 0` para el inicio de sesión de base de datos de device-management. De lo contrario, se pueden rechazar las búsquedas por identificador exacto y las escrituras de inventario.
  2. Después de actualizar, concede `device:esim:identifiers:read` a los roles que necesiten ver EID e ICCID completos o filtrar por identificador exacto. Los demás ven los últimos cuatro dígitos.
  3. Permite que los dispositivos publiquen `esim.inventory` por MQTT. Los informes anteriores a la actualización deben enviarse de nuevo. Un operador con `device:write` y `device:esim:identifiers:read` para todo el inquilino puede introducir el inventario de un dispositivo con `seedDeviceEsim`, que devuelve `false` si el dispositivo ya envió un informe.

## zh-CN

- **如果设备会上报 eSIM 清单，请做好准备。** DeviceChain 现在可以记录设备的 eSIM：其 EID 和配置文件。上报只会记录清单，绝不会切换配置文件。
  1. 如果 PostgreSQL 记录语句或对语句进行日志采样，请为 device-management 的数据库登录账号设置 `log_parameter_max_length = 0`。否则，按精确标识符搜索和写入清单可能会被拒绝。
  2. 升级后，请为需要查看完整 EID 和 ICCID 或按标识符精确筛选的角色授予 `device:esim:identifiers:read`。其他人只能看到末四位。
  3. 允许设备通过 MQTT 发布 `esim.inventory`。升级之前上报过的清单必须重新上报。拥有整个租户的 `device:write` 和 `device:esim:identifiers:read` 权限的操作员可用 `seedDeviceEsim` 录入设备清单；如果设备已上报，该操作会返回 `false`。
