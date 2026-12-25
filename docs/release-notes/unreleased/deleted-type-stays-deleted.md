---
section: whats-new
---

## en

- **A deleted parent stays deleted.** A write that names a parent looked up earlier in the same request no longer writes that parent back if it was deleted in the meantime. This covers creating a device, a device credential, an area, an asset or a customer, and opening, reopening, cancelling or redeeming a device claim. A device, credential, area, asset or customer write now fails because its parent no longer exists. A claim is the exception: it can still record a device that is gone, as it did when the device was deleted after the claim was written. Redeeming a claim while its device is being deleted can also still leave an ownership link from the deleted device to the customer, because this release does not yet order claim redemption against device deletion.
- **A provisioning profile never outlives its device type, and a definition or device type never outlives its device profile.** These writes now fail with "not found" if the type or profile is deleted before the write is saved: creating a provisioning profile or moving it to another type; creating a command, metric or detection-rule definition or moving it to another profile; and creating a device type with a device profile or pointing it at another one. An update that repeats the profile a definition or device type is already on no longer writes the profile back. A delete that starts while such a write is being saved waits for it. Pointing a device type at another profile fails with "device type was modified by another writer; reload and try again" if another request moved it to a different profile in the meantime, or with "a device of this type was modified by another writer; reload and try again" if another request is writing one of its devices at that moment, and moving a device to another device type fails with "device was modified by another writer; reload and try again" if another request changed its type, or its type's profile, in the meantime, or is writing the device at that moment. Moving a definition to another profile is refused the same way while another request is writing that definition. Each of these errors has the code `STALE_WRITE`, and nothing was written. Deleting a type or a profile that a provisioning profile or device type then names is refused because it is in use. Deleting a profile removes a new definition along with the profile's other definitions. If writes for a profile keep arriving, deleting it gives up after about five seconds with an error that says to retry, and deletes nothing. Before, these races could leave a row naming a type or profile that no longer exists. Registrations through such a provisioning profile failed with `PROVISIONING_MISCONFIGURED`.
- **These guarantees start once every pod runs this release.** During the rolling upgrade, a pod of the previous release can still write or delete without them. Once the last pod of the previous release has stopped, run this query against every database that holds device-management data. It only reads, takes no row locks, and gives up instead of waiting behind a schema change, so it is safe on a live instance. It lists every provisioning profile, device type and definition that names a parent missing from its own tenant, and should return no rows:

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

  Move each provisioning profile it lists to an existing type, or delete it. Point each device type at an existing profile, or clear its profile; both work although the profile the type names was deleted or belongs to another tenant. Delete each definition. The query cannot find a parent that a pod of the previous release wrote back after it was deleted, because that parent exists again; delete such a parent again.

## es

- **Un elemento padre eliminado sigue eliminado.** Una escritura que nombra un elemento padre consultado antes en la misma solicitud ya no vuelve a escribirlo si se eliminó entretanto. Esto cubre la creación de un dispositivo, una credencial de dispositivo, un área, un activo o un cliente, y la apertura, reapertura, cancelación o canje de una reclamación de dispositivo. La escritura de un dispositivo, una credencial, un área, un activo o un cliente falla ahora porque su elemento padre ya no existe. La reclamación es la excepción: todavía puede registrar un dispositivo que ya no existe, igual que cuando el dispositivo se eliminaba después de escribir la reclamación. Canjear una reclamación mientras se elimina su dispositivo también puede dejar todavía un vínculo de propiedad del dispositivo eliminado al cliente, porque esta versión aún no ordena el canje de una reclamación respecto a la eliminación del dispositivo.
- **Un perfil de aprovisionamiento nunca sobrevive a su tipo de dispositivo, ni una definición o un tipo de dispositivo a su perfil de dispositivo.** Estas escrituras fallan ahora con «no encontrado» si el tipo o el perfil se elimina antes de guardar la escritura: crear un perfil de aprovisionamiento o cambiarlo a otro tipo; crear una definición de comando, métrica o regla de detección o moverla a otro perfil; y crear un tipo de dispositivo con un perfil de dispositivo o apuntarlo a otro. Una actualización que repite el perfil en el que ya está una definición o un tipo de dispositivo ya no vuelve a escribir ese perfil. Una eliminación que empieza mientras se guarda esa escritura espera a que termine. Apuntar un tipo de dispositivo a otro perfil falla con «device type was modified by another writer; reload and try again» si otra solicitud lo movió entretanto a un perfil distinto, o con «a device of this type was modified by another writer; reload and try again» si otra solicitud está escribiendo uno de sus dispositivos en ese momento, y mover un dispositivo a otro tipo de dispositivo falla con «device was modified by another writer; reload and try again» si otra solicitud cambió entretanto su tipo, o el perfil de su tipo, o está escribiendo el dispositivo en ese momento. Mover una definición a otro perfil se rechaza del mismo modo mientras otra solicitud está escribiendo esa definición. Cada uno de estos errores tiene el código `STALE_WRITE`, y no se escribió nada. Eliminar un tipo o un perfil que entonces nombra un perfil de aprovisionamiento o un tipo de dispositivo se rechaza porque está en uso. Eliminar un perfil quita una nueva definición junto con las demás definiciones del perfil. Si siguen llegando escrituras para un perfil, su eliminación desiste tras unos cinco segundos con un error que indica reintentar, y no elimina nada. Antes, estas carreras podían dejar una fila que nombraba un tipo o un perfil que ya no existía. Los registros a través de un perfil de aprovisionamiento así fallaban con `PROVISIONING_MISCONFIGURED`.
- **Estas garantías empiezan cuando todos los pods ejecutan esta versión.** Durante la actualización gradual, un pod de la versión anterior todavía puede escribir o eliminar sin ellas. Cuando se haya detenido el último pod de la versión anterior, ejecute esta consulta en cada base de datos que contenga datos de device-management. Solo lee, no bloquea filas y desiste en lugar de esperar detrás de un cambio de esquema, por lo que es segura en una instancia en funcionamiento. Lista cada perfil de aprovisionamiento, tipo de dispositivo y definición que nombra un elemento padre que no existe en su propio inquilino, y no debería devolver filas:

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

  Cambie cada perfil de aprovisionamiento que liste a un tipo existente, o elimínelo. Apunte cada tipo de dispositivo a un perfil existente, o quite su perfil; ambas operaciones funcionan aunque el perfil que nombra el tipo se haya eliminado o pertenezca a otro inquilino. Elimine cada definición. La consulta no puede encontrar un elemento padre que un pod de la versión anterior volvió a escribir después de eliminarse, porque ese elemento existe de nuevo; vuelva a eliminarlo.

## zh-CN

- **已删除的父项保持删除状态。** 如果某次写入引用了同一请求中较早查到的父项，而该父项在此期间已被删除，系统不再将其重新写回。这适用于创建设备、设备凭据、区域、资产或客户，以及发起、重新发起、取消或兑现设备认领。设备、凭据、区域、资产或客户的写入现在会失败，因为其父项已不存在。认领是例外：它仍可能记录一个已不存在的设备，与设备在认领写入之后被删除时的情况相同。在设备被删除期间兑现认领，仍可能留下从已删除设备到客户的所有权关联，因为本版本尚未将认领兑现与设备删除排序。
- **预配配置文件不会比其设备类型存在得更久，定义或设备类型也不会比其设备配置文件存在得更久。** 如果类型或配置文件在写入保存之前被删除，以下写入现在会以“未找到”失败：创建预配配置文件或将其改为另一类型；创建命令、指标或检测规则定义或将其移到另一配置文件；以及使用设备配置文件创建设备类型或将其指向另一配置文件。重复定义或设备类型当前所在配置文件的更新不再写回该配置文件。在此类写入保存期间开始的删除会等待其完成。如果另一请求在此期间已将设备类型移到其他配置文件，再将其指向另一配置文件会以“device type was modified by another writer; reload and try again”失败；如果另一请求此刻正在写入该类型的某个设备，则会以“a device of this type was modified by another writer; reload and try again”失败；如果另一请求在此期间更改了设备的类型或其类型的配置文件，或此刻正在写入该设备，将设备移到另一设备类型会以“device was modified by another writer; reload and try again”失败。当另一请求正在写入某个定义时，将该定义移到另一配置文件也会以同样方式被拒绝。这些错误的代码均为 `STALE_WRITE`，且未写入任何内容。此时，删除仍被预配配置文件或设备类型引用的类型或配置文件会因其仍在使用而被拒绝。删除配置文件会把新定义与该配置文件的其他定义一起删除。如果某个配置文件的写入持续到来，删除它会在约五秒后放弃，返回提示重试的错误，且不删除任何内容。此前，这些竞争都可能留下引用已不存在的类型或配置文件的行。经由这种预配配置文件的注册会以 `PROVISIONING_MISCONFIGURED` 失败。
- **这些保证在所有 Pod 都运行此版本后才生效。** 在滚动升级期间，上一版本的 Pod 仍可能在没有这些保证的情况下写入或删除。在上一版本的最后一个 Pod 停止后，请在每个存放 device-management 数据的数据库上运行以下查询。它只读取数据、不锁定行，并且在遇到架构变更时放弃而不是等待，因此可以在运行中的实例上安全执行。它会列出每个引用了在其自身租户中不存在的父项的预配配置文件、设备类型和定义，正常情况下应不返回任何行：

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

  将其列出的每个预配配置文件改为现有类型，或将其删除。将每个设备类型指向现有配置文件，或清除其配置文件；即使该类型引用的配置文件已被删除或属于另一租户，这两种操作也能完成。删除每个定义。该查询无法发现被上一版本的 Pod 在删除后重新写回的父项，因为该父项再次存在；请再次删除此类父项。
