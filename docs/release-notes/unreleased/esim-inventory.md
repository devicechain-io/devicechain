---
section: whats-new
---

## en

- **eSIM in the console and MCP.** Open a device's eSIM tab to see its inventory and where it came from. Authorized operators can record it from the tab. The device list and CSV export share eSIM filters, and exact identifier searches stay out of the URL. MCP device tools include inventory with the caller's identifier permissions.
- **Device eSIM inventory.** Enable MQTT `esim.inventory` reports only after every device-management replica upgrades. A v1.18 replica can put those reports, including their identifiers, in the dead-letter stream. Operators with tenant-wide `device:write` and `device:esim:identifiers:read` can seed one device with `seedDeviceEsim`. It returns false if nothing was stored, including when the device has already reported. Both operations record inventory without switching profiles.
- **Grant eSIM identifier access after rollout.** Wait for every user-management replica to upgrade before granting `device:esim:identifiers:read`. A v1.18 replica can reject updates to a role that holds it. The permission enables full identifiers and exact identifier filters. By default, EID and ICCID show only their last four digits.
- **Suppress PostgreSQL bind parameters before using eSIM identifiers.** If PostgreSQL can log statements through statement logging, duration logging, or sampling, set `log_parameter_max_length = 0` for the device-management database role. Otherwise, exact identifier filters and observation writes are refused.
- GraphQL shows recorded inventory and filters devices by inventory presence or connectivity provider. An EID or ICCID belongs to one device per tenant at a time. Replacing hardware clears the old unit's eSIM inventory.

## es

- **eSIM en la consola y MCP.** Abre la pestaña eSIM de un dispositivo para ver el inventario y su origen. Los operadores autorizados pueden registrarlo desde la pestaña. La lista de dispositivos y la exportación CSV usan los mismos filtros de eSIM. Las búsquedas por identificador exacto se mantienen fuera de la URL. Las herramientas de dispositivos de MCP muestran el inventario según los permisos del usuario sobre los identificadores.
- **Inventario de eSIM de dispositivos.** Habilita los informes MQTT `esim.inventory` cuando se hayan actualizado todas las réplicas de device-management. Una réplica v1.18 puede incluir esos informes y sus identificadores en el flujo de mensajes no procesados. Los operadores con `device:write` y `device:esim:identifiers:read` para todo el tenant pueden registrar el inventario inicial de un dispositivo con `seedDeviceEsim`. Devuelve false si no se guardó nada, por ejemplo, si el dispositivo ya envió un informe. Ambas operaciones registran inventario sin cambiar el perfil activo.
- **Concede acceso a los identificadores de eSIM tras el despliegue.** Espera a que se actualicen todas las réplicas de user-management antes de conceder `device:esim:identifiers:read`. Una réplica de v1.18 puede rechazar cambios en un rol que tenga ese permiso. El permiso permite consultar los identificadores completos y filtrar por coincidencia exacta. Por defecto, el EID y el ICCID solo muestran sus últimos cuatro dígitos.
- **Oculta los parámetros de consulta de PostgreSQL antes de usar identificadores de eSIM.** Si PostgreSQL puede registrar sentencias por configuración de registro, por duración o por muestreo, establece `log_parameter_max_length = 0` para el rol de base de datos de device-management. De lo contrario, se rechazan los filtros por identificador exacto y el registro de observaciones.
- GraphQL muestra el inventario registrado y filtra dispositivos por presencia de inventario o proveedor de conectividad. Un EID o ICCID pertenece a un solo dispositivo del tenant a la vez. Al reemplazar el hardware se borra el inventario de eSIM de la unidad anterior.

## zh-CN

- **控制台和 MCP 中的 eSIM。** 在设备的 eSIM 选项卡中查看清单及其来源，获授权的操作员可在此录入。设备列表和 CSV 导出使用相同的 eSIM 筛选条件，按完整标识符搜索时，标识符不会进入网址。MCP 设备工具根据调用者的标识符权限显示清单。
- **设备 eSIM 清单。** 请在所有 device-management 副本升级后启用 MQTT `esim.inventory` 上报。v1.18 副本可能会将报告及其标识符写入死信流。拥有整个租户的 `device:write` 和 `device:esim:identifiers:read` 权限的操作员可用 `seedDeviceEsim` 为单台设备录入初始清单。如果未保存数据（例如设备已上报），该操作会返回 false。两种操作均只记录清单，不切换配置文件。
- **部署完成后授予 eSIM 标识符访问权限。** 等待所有 user-management 副本升级后，再授予 `device:esim:identifiers:read`。v1.18 副本可能拒绝更新已获此权限的角色。该权限允许查看完整标识符并按标识符精确筛选。默认仅显示 EID 和 ICCID 的末四位。
- **使用 eSIM 标识符前禁止 PostgreSQL 记录绑定参数。** 如果 PostgreSQL 可通过语句日志、耗时日志或采样记录语句，请为 device-management 数据库角色设置 `log_parameter_max_length = 0`。否则会拒绝按标识符精确筛选以及写入观测记录。
- GraphQL 可显示已记录的清单，并按是否有清单或连接服务提供商筛选设备。同一租户中，一个 EID 或 ICCID 同一时间只属于一台设备。更换硬件会清除旧设备的 eSIM 清单。
