---
section: before-upgrade
order: 40
---

## en

- **Device attribute writes need PostgreSQL's default isolation level.** If you raised `default_transaction_isolation` above `read committed` on the server, the database or a DeviceChain login, reset it before you upgrade. Otherwise device-management stops its upgrade with an error that names the setting, and the previous pods keep serving. After you reset it, restart device-management to finish. Keep it at `read committed` afterwards: at any other level the database refuses changes to a device's `SHARED` attributes, including from older connections still using a higher isolation level during the rollout.
  - To check, run `SHOW default_transaction_isolation;` in the instance database with the login that device-management uses. The default PostgreSQL installation needs no change.

## es

- **Las escrituras de atributos de dispositivo necesitan el nivel de aislamiento predeterminado de PostgreSQL.** Si ha elevado `default_transaction_isolation` por encima de `read committed` en el servidor, en la base de datos o en un inicio de sesión de DeviceChain, restablézcalo antes de actualizar. De lo contrario, device-management detiene su actualización con un error que indica el ajuste, y los pods anteriores siguen prestando servicio. Después de restablecerlo, reinicie device-management para terminar. Manténgalo después en `read committed`: en cualquier otro nivel, la base de datos rechaza los cambios en los atributos `SHARED` de un dispositivo, incluso si proceden de conexiones anteriores que siguen usando un nivel superior durante el despliegue.
  - Para comprobarlo, ejecute `SHOW default_transaction_isolation;` en la base de datos de la instancia con el inicio de sesión que usa device-management. La instalación predeterminada de PostgreSQL no requiere ningún cambio.

## zh-CN

- **设备属性写入需要 PostgreSQL 的默认隔离级别。** 如果您在服务器、数据库或 DeviceChain 登录上将 `default_transaction_isolation` 提高到了 `read committed` 以上，请在升级前将其重置。否则，device-management 会停止升级并报告指明该设置的错误，旧版 Pod 会继续提供服务。重置后，重启 device-management 即可完成升级。此后请保持 `read committed`：在任何其他级别下，数据库都会拒绝更改设备的 `SHARED` 属性。滚动升级期间，如果旧连接仍使用较高的隔离级别，其写入也会被拒绝。
  - 如需检查，请使用 device-management 所用的登录在实例数据库中运行 `SHOW default_transaction_isolation;`。默认的 PostgreSQL 安装无需更改。
