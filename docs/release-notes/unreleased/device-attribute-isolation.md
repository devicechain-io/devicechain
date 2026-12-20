---
section: before-upgrade
order: 40
---

## en

- **Use `read committed` for PostgreSQL device attribute writes.** The database refuses changes to a device's `SHARED` attributes at any other isolation level, including in pre-existing sessions during the rollout.
  - Before the upgrade, run `SHOW default_transaction_isolation;` in the instance database with the device-management login. Reset any server, database or login override to `read committed` and ensure existing sessions writing these attributes also use it. Device-management stops its upgrade with an error naming the setting if the default differs, and the previous pods keep serving. Reset the setting and restart device-management to finish. Keep the setting at `read committed` after the upgrade. Default PostgreSQL installations need no change.

## es

- **Usa `read committed` para escribir atributos de dispositivo en PostgreSQL.** La base de datos rechaza cambios en los atributos `SHARED` de un dispositivo con cualquier otro nivel de aislamiento, incluso en sesiones abiertas antes del despliegue.
  - Antes de actualizar, ejecuta `SHOW default_transaction_isolation;` en la base de datos de la instancia con la cuenta de device-management. Restablece a `read committed` los ajustes del servidor, de la base de datos o de la cuenta que cambien el valor predeterminado y comprueba que las sesiones abiertas que escriben estos atributos también usen ese nivel. Si el valor predeterminado es distinto, device-management detiene la actualización con un error que indica el ajuste y los pods anteriores siguen prestando servicio. Corrige el ajuste y reinicia device-management para terminar. Mantén el valor en `read committed` después de actualizar. Las instalaciones de PostgreSQL con los valores predeterminados no requieren cambios.

## zh-CN

- **写入设备属性时使用 PostgreSQL 的 `read committed` 隔离级别。** 数据库会拒绝在其他隔离级别下修改设备的 `SHARED` 属性，包括滚动部署期间已打开的会话。
  - 升级前，请使用 device-management 的登录账号在实例数据库中执行 `SHOW default_transaction_isolation;`。将服务器、数据库或登录账号中覆盖默认值的设置重置为 `read committed`，并确保写入这些属性的现有会话也使用该级别。默认值不同时，device-management 会停止升级并报告该设置，旧 Pod 会继续提供服务。重置设置并重启 device-management 以完成升级。升级后仍请保持 `read committed`。使用默认设置的 PostgreSQL 安装无需更改。
