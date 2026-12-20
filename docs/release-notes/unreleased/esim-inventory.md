---
section: whats-new
---

## en

- **Device eSIM inventory.** After rollout, devices can publish `esim.inventory` over MQTT. Operators with tenant-wide `device:write` and `device:esim:identifiers:read` can seed one device with `seedDeviceEsim`. It returns false if nothing was stored, including when the device has already reported. Both operations record inventory without switching profiles.
- **Grant eSIM identifier access after rollout.** Wait for every user-management replica to upgrade before granting `device:esim:identifiers:read`. A v1.18 replica can reject updates to a role that holds it. The permission enables full identifiers and exact identifier filters. By default, EID and ICCID show only their last four digits.
- **Suppress PostgreSQL bind parameters before using eSIM identifiers.** If PostgreSQL can log statements through statement logging, duration logging, or sampling, set `log_parameter_max_length = 0` for the device-management database role. Otherwise, exact identifier filters and observation writes are refused.
- GraphQL shows recorded inventory and filters devices by inventory presence or connectivity provider. An EID or ICCID belongs to one device per tenant at a time. Replacing hardware clears the old unit's eSIM inventory.

## es

- **Inventario de eSIM de dispositivos.** Tras el despliegue, los dispositivos pueden publicar `esim.inventory` por MQTT. Los operadores con `device:write` y `device:esim:identifiers:read` para todo el tenant pueden registrar el inventario inicial de un dispositivo con `seedDeviceEsim`. Devuelve false si no se guardó nada, por ejemplo, si el dispositivo ya envió un informe. Ambas operaciones registran inventario sin cambiar el perfil activo.
- **Concede acceso a los identificadores de eSIM tras el despliegue.** Espera a que se actualicen todas las réplicas de user-management antes de conceder `device:esim:identifiers:read`. Una réplica de v1.18 puede rechazar cambios en un rol que tenga ese permiso. El permiso permite consultar los identificadores completos y filtrar por coincidencia exacta. Por defecto, el EID y el ICCID solo muestran sus últimos cuatro dígitos.
- **Oculta los parámetros de consulta de PostgreSQL antes de usar identificadores de eSIM.** Si PostgreSQL puede registrar sentencias por configuración de registro, por duración o por muestreo, establece `log_parameter_max_length = 0` para el rol de base de datos de device-management. De lo contrario, se rechazan los filtros por identificador exacto y el registro de observaciones.
- GraphQL muestra el inventario registrado y filtra dispositivos por presencia de inventario o proveedor de conectividad. Un EID o ICCID pertenece a un solo dispositivo del tenant a la vez. Al reemplazar el hardware se borra el inventario de eSIM de la unidad anterior.

## zh-CN

- **设备 eSIM 清单。** 滚动部署完成后，设备可通过 MQTT 发布 `esim.inventory`。拥有整个租户的 `device:write` 和 `device:esim:identifiers:read` 权限的操作员可用 `seedDeviceEsim` 为单台设备录入初始清单。如果未保存数据（例如设备已上报），该操作会返回 false。两种操作均只记录清单，不切换配置文件。
- **部署完成后授予 eSIM 标识符访问权限。** 等待所有 user-management 副本升级后，再授予 `device:esim:identifiers:read`。v1.18 副本可能拒绝更新已获此权限的角色。该权限允许查看完整标识符并按标识符精确筛选。默认仅显示 EID 和 ICCID 的末四位。
- **使用 eSIM 标识符前禁止 PostgreSQL 记录绑定参数。** 如果 PostgreSQL 可通过语句日志、耗时日志或采样记录语句，请为 device-management 数据库角色设置 `log_parameter_max_length = 0`。否则会拒绝按标识符精确筛选以及写入观测记录。
- GraphQL 可显示已记录的清单，并按是否有清单或连接服务提供商筛选设备。同一租户中，一个 EID 或 ICCID 同一时间只属于一台设备。更换硬件会清除旧设备的 eSIM 清单。
