---
section: before-upgrade
---

## en

- **Schedule hardware swaps before upgrading.** The upgrade blocks `replaceDevice` before the first service rolls. Replacement remains unavailable in this build because the services cannot yet verify that all work for the outgoing unit has stopped. A refused swap leaves the existing credentials in place. The console's **Replacement** tab shows a notice instead of the form and keeps the history of earlier replacements.
- **If the upgrade fails partway, replacement stays blocked on the previous release.** A pre-upgrade step installs the block in the database before any service rolls. If a later step of the same upgrade fails, the block stays in place, so the previous release's `replaceDevice` is refused too until the upgrade completes. Fix the cause and run `dcctl upgrade` again. The upgrade log names the failing step.
- **If the upgrade stops because the replacement block is not active,** the database was changed by hand or restored from a dump that dropped or switched off the block, and the upgrade refuses to continue. Turn it back on with `ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement;` signed in as the instance's database owner, then run `dcctl upgrade` again. If the trigger is missing entirely, delete the row with id `20270410000033` from device-management's migration table, `device_management_migrations`, and run `dcctl upgrade` again: the upgrade reinstalls the block.
- **If the replacement step times out on a lock or a connection,** a service from the earlier, unfinished upgrade still holds the replacement history or the database connections. Wait for that rollout to settle, or stop the session the error names, then run `dcctl upgrade` again.

## es

- **Programe los cambios de equipo antes de actualizar.** La actualización bloquea `replaceDevice` antes de actualizar el primer servicio. Esta versión mantiene el bloqueo porque los servicios aún no pueden verificar que haya cesado toda la actividad pendiente de la unidad anterior. Si se rechaza el cambio, se conservan las credenciales existentes. La pestaña **Sustitución** de la consola muestra un aviso en lugar del formulario y conserva el historial de sustituciones anteriores.
- **Si la actualización falla a mitad, la sustitución sigue bloqueada en la versión anterior.** Un paso previo a la actualización instala el bloqueo en la base de datos antes de actualizar ningún servicio. Si después falla otro paso de la misma actualización, el bloqueo se mantiene, de modo que `replaceDevice` de la versión anterior también se rechaza hasta que la actualización termine. Corrija la causa y vuelva a ejecutar `dcctl upgrade`. El registro de la actualización indica el paso que falló.
- **Si la actualización se detiene porque el bloqueo de sustitución no está activo,** la base de datos se modificó a mano o se restauró desde un volcado que eliminó o desactivó el bloqueo, y la actualización se niega a continuar. Vuelva a activarlo con `ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement;` con la sesión iniciada como propietario de la base de datos de la instancia y vuelva a ejecutar `dcctl upgrade`. Si el disparador falta por completo, elimine la fila con id `20270410000033` de la tabla de migraciones de device-management, `device_management_migrations`, y vuelva a ejecutar `dcctl upgrade`: la actualización vuelve a instalar el bloqueo.
- **Si el paso de sustitución agota el tiempo de espera de un bloqueo o una conexión,** un servicio de la actualización anterior, aún sin terminar, mantiene ocupado el historial de sustituciones o las conexiones a la base de datos. Espere a que ese despliegue termine, o detenga la sesión que indica el error, y vuelva a ejecutar `dcctl upgrade`.

## zh-CN

- **请在升级前安排硬件更换。** 升级流程会在更新第一个服务之前禁用 `replaceDevice`。由于各服务还无法确认旧设备的所有待处理任务均已停止，此版本将继续禁用更换操作。更换请求被拒绝时，现有凭据保持不变。控制台的 **Replacement** 选项卡会显示一条提示而不是表单，并保留此前的更换历史。
- **如果升级中途失败，旧版本上的更换仍保持禁用。** 升级前的一个步骤会在任何服务更新之前，先在数据库中安装该禁用机制。如果同一次升级的后续步骤失败，该机制仍会保留，因此在升级完成之前，旧版本的 `replaceDevice` 同样会被拒绝。请排除故障原因后再次运行 `dcctl upgrade`。升级日志会指出失败的步骤。
- **如果升级因更换禁用机制未生效而停止，** 说明数据库曾被手动修改，或从删除、关闭了该机制的转储中恢复，升级会拒绝继续。请以实例数据库所有者身份登录，执行 `ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement;` 重新启用它，然后再次运行 `dcctl upgrade`。如果该触发器已完全不存在，请从 device-management 的迁移表 `device_management_migrations` 中删除 id 为 `20270410000033` 的行，然后再次运行 `dcctl upgrade`：升级会重新安装该禁用机制。
- **如果更换步骤因锁或连接而超时，** 说明上一次未完成的升级中仍有服务占用着更换历史或数据库连接。请等待该次部署稳定下来，或终止错误信息中指出的会话，然后再次运行 `dcctl upgrade`。
