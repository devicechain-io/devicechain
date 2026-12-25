---
section: before-upgrade
---

## en

- **Prepare for eSIM inventory before upgrading.**
  1. If PostgreSQL logs statements, logs slow statements, or samples statements or transactions, set `log_parameter_max_length = 0` for the device-management database role before upgrading. Otherwise PostgreSQL logging can cause exact identifier searches and inventory writes to be refused.
  2. Wait for all replicas to finish upgrading, including user-management and device-management.
  3. Grant `device:esim:identifiers:read` to roles that need full EIDs and ICCIDs or exact identifier filters. A v1.18 user-management replica can reject updates to a role with this permission. By default, only the last four digits are shown.
  4. Enable devices to publish `esim.inventory` over MQTT. Devices that sent reports before these steps were complete must send them again. Operators with tenant-wide `device:write` and `device:esim:identifiers:read` can seed a device with `seedDeviceEsim`. It returns false if nothing was stored, including when the device has already reported. Both operations record inventory without switching profiles.
- **eSIM in the console and MCP.** The device's eSIM tab shows its inventory and source, and authorized operators can record it there. The device list and CSV export share eSIM filters. Exact identifier searches stay out of the URL. MCP device tools respect the caller's identifier permissions.
- GraphQL shows recorded inventory and filters devices by inventory presence or connectivity provider. An EID or ICCID belongs to one device per tenant at a time. For hardware replaced before the upgrade, reconnect the incoming unit and report its own inventory after the rollout.

## es

- **Prepara el inventario de eSIM antes de actualizar.**
  1. Si PostgreSQL registra sentencias, registra sentencias lentas o muestrea sentencias o transacciones, establece `log_parameter_max_length = 0` para el rol de base de datos de device-management antes de actualizar. De lo contrario, la configuración de registro de PostgreSQL puede hacer que se rechacen las búsquedas por identificador exacto y las escrituras de inventario.
  2. Espera a que terminen de actualizarse todas las réplicas, incluidas las de user-management y device-management.
  3. Concede `device:esim:identifiers:read` a los roles que necesiten ver EID e ICCID completos o filtrar por coincidencia exacta. Una réplica de user-management en v1.18 puede rechazar cambios en un rol con ese permiso. Por defecto solo se muestran los últimos cuatro dígitos.
  4. Habilita la publicación de `esim.inventory` por MQTT en los dispositivos. Los dispositivos que enviaron informes antes de completar estos pasos deben volver a enviarlos. Los operadores con `device:write` y `device:esim:identifiers:read` para todo el inquilino pueden registrar el inventario inicial de un dispositivo con `seedDeviceEsim`. Devuelve false si no se guardó nada, por ejemplo, si el dispositivo ya envió un informe. Ambas operaciones registran inventario sin cambiar el perfil activo.
- **eSIM en la consola y MCP.** La pestaña eSIM del dispositivo muestra el inventario y su origen. Los operadores autorizados pueden registrarlo allí. La lista de dispositivos y la exportación CSV comparten los filtros de eSIM. Las búsquedas por identificador exacto se mantienen fuera de la URL. Las herramientas de MCP respetan los permisos del usuario sobre los identificadores.
- GraphQL muestra el inventario registrado y filtra dispositivos por presencia de inventario o proveedor de conectividad. Un EID o ICCID pertenece a un solo dispositivo del inquilino a la vez. Si el equipo se sustituyó antes de actualizar, vuelva a conectar la unidad nueva y envíe su inventario después del despliegue.

## zh-CN

- **升级前为 eSIM 清单做好准备。**
  1. 如果 PostgreSQL 记录语句或慢语句，或对语句或事务进行日志采样，请在升级前为 device-management 数据库角色设置 `log_parameter_max_length = 0`。否则，PostgreSQL 的日志设置可能导致精确标识符查询和清单写入被拒绝。
  2. 等待所有副本完成升级，包括 user-management 和 device-management。
  3. 为需要查看完整 EID 和 ICCID 或按标识符精确筛选的角色授予 `device:esim:identifiers:read`。v1.18 的 user-management 副本可能拒绝更新拥有此权限的角色。默认仅显示末四位。
  4. 启用设备通过 MQTT 发布 `esim.inventory`。在这些步骤完成前已上报的设备必须重新上报。拥有整个租户的 `device:write` 和 `device:esim:identifiers:read` 权限的操作员可用 `seedDeviceEsim` 为单台设备录入初始清单。如果未保存数据（例如设备已上报），该操作会返回 false。两种操作均只记录清单，不切换配置文件。
- **控制台和 MCP 中的 eSIM。** 设备的 eSIM 选项卡显示清单及其来源，获授权的操作员可在此录入。设备列表和 CSV 导出共用 eSIM 筛选条件。精确搜索所用的标识符不会进入网址。MCP 设备工具遵循调用者的标识符权限。
- GraphQL 可显示已记录的清单，并按是否有清单或连接服务提供商筛选设备。同一租户中，一个 EID 或 ICCID 同一时间只属于一台设备。对于升级前已更换的硬件，请在部署完成后重新连接新设备，并上报新设备的清单。
