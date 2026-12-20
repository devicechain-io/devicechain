---
section: whats-new
---

## en

- **eSIM in the console and MCP.** Open a device's eSIM tab to see its inventory and where it came from. Authorized operators can record it from the tab. The device list and CSV export share eSIM filters, and exact identifier searches stay out of the URL. MCP device tools include inventory with the caller's identifier permissions.

- **Device eSIM inventory.** After rollout, devices can publish `esim.inventory` over MQTT. Operators with tenant-wide `device:write` and `device:esim:identifiers:read` can seed one device through `seedDeviceEsim`. It returns false if nothing was stored, including when the unit has already reported. Neither operation switches profiles. GraphQL can show a device's recorded eSIM and filter devices by inventory presence or connectivity provider. EID and ICCID show only their last four digits by default. Viewing full identifiers or filtering by an exact identifier requires `device:esim:identifiers:read`. An EID or ICCID belongs to one device in a tenant at a time, and replacing a device's hardware clears the old unit's eSIM. If PostgreSQL logs SQL statements, use `log_parameter_max_length = 0` for the device-management database role before using exact identifier filters or recording observations.

## es

- **eSIM en la consola y MCP.** Abre la pestaña eSIM de un dispositivo para ver el inventario y su origen. Los operadores autorizados pueden registrarlo desde la pestaña. La lista de dispositivos y la exportación CSV usan los mismos filtros de eSIM. Las búsquedas por identificador exacto se mantienen fuera de la URL. Las herramientas de dispositivos de MCP muestran el inventario según los permisos del usuario sobre los identificadores.

- **Inventario de eSIM de dispositivos.** Tras la actualización, los dispositivos pueden publicar `esim.inventory` por MQTT. Los operadores con `device:write` y `device:esim:identifiers:read` para todo el tenant pueden registrar el inventario inicial de un dispositivo con `seedDeviceEsim`. La mutación devuelve false si no se guardó nada, por ejemplo, si la unidad ya envió un informe. Ninguna de estas operaciones cambia el perfil activo. GraphQL puede mostrar la eSIM registrada de un dispositivo y filtrar los dispositivos por la presencia de inventario o por proveedor de conectividad. De forma predeterminada, el EID y el ICCID solo muestran sus últimos cuatro dígitos. Consultar los identificadores completos o filtrar por un identificador exacto requiere el permiso `device:esim:identifiers:read`. Un EID o ICCID pertenece a un solo dispositivo del tenant a la vez, y al reemplazar el hardware de un dispositivo se borra la eSIM de la unidad anterior. Si PostgreSQL registra sentencias SQL, configure `log_parameter_max_length = 0` para el rol de base de datos de device-management antes de filtrar por identificador exacto o registrar observaciones.

## zh-CN

- **控制台和 MCP 中的 eSIM。** 在设备的 eSIM 选项卡中查看清单及其来源，获授权的操作员可在此录入。设备列表和 CSV 导出使用相同的 eSIM 筛选条件，按完整标识符搜索时，标识符不会进入网址。MCP 设备工具根据调用者的标识符权限显示清单。

- **设备 eSIM 清单。** 升级完成后，设备可通过 MQTT 发布 `esim.inventory`。拥有整个租户的 `device:write` 和 `device:esim:identifiers:read` 权限的操作员可使用 `seedDeviceEsim` 为单台设备录入初始清单。如果未保存数据（例如设备已上报过清单），该操作会返回 false。两种操作均不会切换配置文件。GraphQL 可以显示设备已记录的 eSIM 信息，并按是否有清单记录或连接服务提供商筛选设备。默认仅显示 EID 和 ICCID 的末四位。查看完整标识符或按完整标识符精确筛选需要 `device:esim:identifiers:read` 权限。在同一租户中，一个 EID 或 ICCID 同一时间只属于一台设备；更换设备硬件时，会清除旧硬件的 eSIM 信息。如果 PostgreSQL 记录 SQL 语句，请在使用精确标识符筛选或记录清单之前，为 device-management 数据库角色设置 `log_parameter_max_length = 0`。
