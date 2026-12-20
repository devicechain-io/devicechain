---
section: whats-new
---

## en

- **Device eSIM inventory.** GraphQL can show a device's recorded eSIM and filter devices by inventory presence or connectivity provider. EID and ICCID show only their last four digits by default. Viewing full identifiers or filtering by an exact identifier requires `device:esim:identifiers:read`. An EID or ICCID belongs to one device in a tenant at a time, and replacing a device's hardware clears the old unit's eSIM. During a rolling upgrade, retry a device read that returns 0A000 while an older replica refreshes its cached database statement. If PostgreSQL logs SQL statements, use `log_parameter_max_length = 0` for the device-management database role before using exact identifier filters or recording observations.

## es

- **Inventario de eSIM de dispositivos.** GraphQL puede mostrar la eSIM registrada de un dispositivo y filtrar los dispositivos por la presencia de inventario o por proveedor de conectividad. De forma predeterminada, el EID y el ICCID solo muestran sus últimos cuatro dígitos. Consultar los identificadores completos o filtrar por un identificador exacto requiere el permiso `device:esim:identifiers:read`. Un EID o ICCID pertenece a un solo dispositivo del tenant a la vez, y al reemplazar el hardware de un dispositivo se borra la eSIM de la unidad anterior. Durante una actualizaci?n gradual, reintente una lectura si una r?plica anterior devuelve 0A000 al renovar una consulta en cach?. Si PostgreSQL registra sentencias SQL, configure `log_parameter_max_length = 0` para el rol de base de datos de device-management antes de filtrar por identificador exacto o registrar observaciones.

## zh-CN

- **设备 eSIM 清单。** GraphQL 可以显示设备已记录的 eSIM 信息，并按是否有清单记录或连接服务提供商筛选设备。默认仅显示 EID 和 ICCID 的末四位。查看完整标识符或按完整标识符精确筛选需要 `device:esim:identifiers:read` 权限。在同一租户中，一个 EID 或 ICCID 同一时间只属于一台设备；更换设备硬件时，会清除旧硬件的 eSIM 信息。
