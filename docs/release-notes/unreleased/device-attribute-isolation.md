---
section: before-upgrade
order: 40
---

## en

- **Use `read committed` for PostgreSQL writes.** Default PostgreSQL installations need no change. The database refuses changes to a device's `SHARED` attributes, and changes to a tenant's partition or pin, at any stricter isolation level.
  - Before the upgrade, run `SHOW default_transaction_isolation;` in the instance database with the instance's login. If it answers anything else, reset the server, database or login override to `read committed`, and restart any external connection pooler such as PgBouncer so that its connections pick up the new setting. Keep the setting after the upgrade.
  - `dcctl upgrade` checks each login that writes device attributes before it stops the services. If it refuses, follow the instructions it prints and run it again.

## es

- **Usa `read committed` para escribir en PostgreSQL.** Las instalaciones de PostgreSQL con los valores predeterminados no requieren cambios. La base de datos rechaza los cambios en los atributos `SHARED` de un dispositivo, y los cambios de la partición o la fijación de un inquilino, con cualquier nivel de aislamiento más estricto.
  - Antes de actualizar, ejecuta `SHOW default_transaction_isolation;` en la base de datos de la instancia con el inicio de sesión de la instancia. Si responde otra cosa, restablece a `read committed` el ajuste del servidor, de la base de datos o de la cuenta, y reinicia cualquier gestor externo de conexiones, como PgBouncer, para que sus conexiones usen el nuevo valor. Mantén el ajuste después de actualizar.
  - `dcctl upgrade` comprueba, antes de detener los servicios, cada cuenta que escribe atributos de dispositivo. Si se niega a continuar, sigue las instrucciones que muestra y vuelve a ejecutarlo.

## zh-CN

- **写入 PostgreSQL 时使用 `read committed` 隔离级别。** 使用默认设置的 PostgreSQL 安装无需更改。在任何更严格的隔离级别下，数据库会拒绝修改设备的 `SHARED` 属性，也会拒绝修改租户的分区或固定设置。
  - 升级前，请使用实例的登录账号在实例数据库中执行 `SHOW default_transaction_isolation;`。如果返回其他值，请将服务器、数据库或登录账号中的覆盖设置重置为 `read committed`，并重启 PgBouncer 等外部连接池，让其连接使用新设置。升级后仍请保持该设置。
  - `dcctl upgrade` 会在停止服务之前检查每个写入设备属性的登录账号。如果它拒绝执行，请按照提示操作，然后重新运行。
