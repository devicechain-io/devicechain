---
section: whats-new
order: 748
---

## en

- **Deleted records stay deleted, and types and profiles are not left behind.**
  - A write that names a type, profile or other parent no longer brings that parent back if it was deleted a moment earlier. The write fails with "not found". Two gaps remain when a device is deleted while its claim is created or redeemed: the claim can still record that device, or an ownership link to it can remain.
  - Moving a device to another type, or a type or definition to another profile, answers `STALE_WRITE` when another request is changing the same rows. Nothing was written: reload and try again.
  - A type or profile in use cannot be deleted. Deleting a profile that keeps receiving writes gives up after about five seconds and deletes nothing.
- **Check once for records that v1.18 left behind.** After the upgrade, run this query against every database that holds device-management data. It only reads, and it should return no rows. A provisioning profile in the result is why registrations through it fail with `PROVISIONING_MISCONFIGURED`.

    ```sql
    BEGIN READ ONLY;
    SET LOCAL lock_timeout = '2s';
    SET LOCAL statement_timeout = '60s';
    SELECT 'provisioning_profiles' AS tbl, c.tenant_id, c.token
      FROM "device-management".provisioning_profiles c
      LEFT JOIN "device-management".device_types p
        ON p.id = c.device_type_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'device_types', c.tenant_id, c.token
      FROM "device-management".device_types c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND c.profile_id IS NOT NULL AND p.id IS NULL
    UNION ALL
    SELECT 'command_definitions', c.tenant_id, c.token
      FROM "device-management".command_definitions c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'metric_definitions', c.tenant_id, c.token
      FROM "device-management".metric_definitions c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'detection_rules', c.tenant_id, c.token
      FROM "device-management".detection_rules c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL;
    COMMIT;
    ```

  Move each provisioning profile it lists to an existing type, or delete it. Point each device type at an existing profile, or clear its profile. Delete each definition. The query cannot find a parent that v1.18 brought back, because that parent exists again. Delete such a parent again.

## es

- **Los registros eliminados siguen eliminados y no quedan tipos ni perfiles huérfanos.**
  - Una escritura que nombra un tipo, un perfil u otro elemento padre ya no lo recupera si se eliminó un momento antes. La escritura falla con «no encontrado». Quedan dos casos sin cubrir cuando se elimina un dispositivo mientras se crea o se canjea su reclamación: la reclamación todavía puede registrar ese dispositivo, o puede quedar un vínculo de propiedad con él.
  - Mover un dispositivo a otro tipo, o un tipo o una definición a otro perfil, responde `STALE_WRITE` cuando otra solicitud está cambiando las mismas filas. No se ha escrito nada: vuelve a leer los datos e inténtalo de nuevo.
  - No se puede eliminar un tipo o un perfil en uso. La eliminación de un perfil que sigue recibiendo escrituras desiste tras unos cinco segundos y no elimina nada.
- **Comprueba una vez si v1.18 dejó registros huérfanos.** Después de actualizar, ejecuta esta consulta en cada base de datos que contenga datos de device-management. Solo lee y no debería devolver filas. Si aparece un perfil de aprovisionamiento, los registros de dispositivos que lo usan fallan con `PROVISIONING_MISCONFIGURED`.

    ```sql
    BEGIN READ ONLY;
    SET LOCAL lock_timeout = '2s';
    SET LOCAL statement_timeout = '60s';
    SELECT 'provisioning_profiles' AS tbl, c.tenant_id, c.token
      FROM "device-management".provisioning_profiles c
      LEFT JOIN "device-management".device_types p
        ON p.id = c.device_type_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'device_types', c.tenant_id, c.token
      FROM "device-management".device_types c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND c.profile_id IS NOT NULL AND p.id IS NULL
    UNION ALL
    SELECT 'command_definitions', c.tenant_id, c.token
      FROM "device-management".command_definitions c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'metric_definitions', c.tenant_id, c.token
      FROM "device-management".metric_definitions c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'detection_rules', c.tenant_id, c.token
      FROM "device-management".detection_rules c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL;
    COMMIT;
    ```

  Cambia cada perfil de aprovisionamiento que aparezca a un tipo existente, o elimínalo. Asigna a cada tipo de dispositivo un perfil existente, o quita su perfil. Elimina cada definición. La consulta no puede encontrar un elemento padre que v1.18 recuperó, porque ese elemento existe de nuevo. Vuelve a eliminarlo.

## zh-CN

- **已删除的记录保持删除状态，不会留下失去父项的类型或配置文件。**
  - 写入所引用的类型、配置文件或其他父项如果刚刚被删除，该写入不再将其恢复，而是以“未找到”失败。如果在创建或兑现设备认领时删除该设备，仍有两种情况未覆盖：认领仍可能记录该设备，或者仍可能留下指向它的归属关联。
  - 将设备移到另一类型，或将类型或定义移到另一配置文件时，如果另一请求正在更改相同的行，会返回 `STALE_WRITE`。未写入任何内容：请重新读取后重试。
  - 正在使用的类型或配置文件无法删除。如果某个配置文件持续收到写入，删除操作会在约五秒后放弃，且不删除任何内容。
- **检查一次 v1.18 遗留的记录。** 升级后，请在每个存放 device-management 数据的数据库上运行以下查询。它只读取数据，正常情况下不返回任何行。如果结果中有预配配置文件，通过它进行的注册会以 `PROVISIONING_MISCONFIGURED` 失败。

    ```sql
    BEGIN READ ONLY;
    SET LOCAL lock_timeout = '2s';
    SET LOCAL statement_timeout = '60s';
    SELECT 'provisioning_profiles' AS tbl, c.tenant_id, c.token
      FROM "device-management".provisioning_profiles c
      LEFT JOIN "device-management".device_types p
        ON p.id = c.device_type_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'device_types', c.tenant_id, c.token
      FROM "device-management".device_types c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND c.profile_id IS NOT NULL AND p.id IS NULL
    UNION ALL
    SELECT 'command_definitions', c.tenant_id, c.token
      FROM "device-management".command_definitions c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'metric_definitions', c.tenant_id, c.token
      FROM "device-management".metric_definitions c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'detection_rules', c.tenant_id, c.token
      FROM "device-management".detection_rules c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL;
    COMMIT;
    ```

  将列出的每个预配配置文件改为现有类型，或将其删除。将每个设备类型指向现有配置文件，或清除其配置文件。删除每个定义。该查询无法发现被 v1.18 恢复的父项，因为该父项已重新存在。请再次删除此类父项。
