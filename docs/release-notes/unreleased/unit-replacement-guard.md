---
section: before-upgrade
order: 35
---

## en

- **Finish hardware replacements before you upgrade.** While you are still on v1.18, save the new unit's credentials and confirm that it can connect. The upgrade blocks `replaceDevice` and replacement is available again when it has finished. **A device that was replaced on v1.18 cannot be replaced again on v2.0**: register its new hardware as a new device.
- **Finish or abort firmware rollouts before you upgrade.** v2.0 does not update the devices that a v1.18 rollout has not reached yet, and that rollout stays open. Abort it and start a new one after the upgrade.
- **Let commands for HTTP pull devices finish before you upgrade.** v2.0 does not hand out a command that v1.18 queued for a device on the HTTP pull channel, and it does not accept the device's acknowledgement or response to one. Let the devices collect and answer their commands first, or send the open ones again after the upgrade. MQTT devices are not affected.
- **Let campaign cycles finish before you upgrade.** A campaign plans each cycle up to 36 hours ahead. In a cycle that v1.18 planned, v2.0 skips every device that has not been sent its command yet, with the reason `DEVICE_REPLACED`. If such a cycle must run, delete the campaign and create it again after the upgrade.
- **After the upgrade, a retry reaches fewer devices.** Retrying a command batch or a campaign cycle leaves out devices that were refused the first time, and devices from a batch or cycle that was sent before the upgrade. Send those devices a new command.
- **If the upgrade stops at the replacement block,** fix the cause and run `dcctl upgrade` again. The log names the step that failed.
  - **A lock or connection timeout:** another session holds a lock that the migration needs, or the database has no free connection. The error names the table when the database reports it. End the blocking session.
  - **The block is not active:** it is missing, switched off or altered, for example after a manual change or a restore. Sign in to the relational database with the login in the Secret `dci-<instance>-rdb-dm-serve`. If it was only switched off, run `ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement;`. If its trigger or function is missing or changed, run `DELETE FROM "device-management".device_management_migrations WHERE id = '20270412000033';` and check that it reports exactly one deleted row. The next upgrade run installs the block again.

## es

- **Termina las sustituciones de hardware antes de actualizar.** Mientras sigas en v1.18, guarda las credenciales de la unidad nueva y confirma que puede conectarse. La actualización bloquea `replaceDevice`, y la sustitución vuelve a estar disponible cuando termina. **Un dispositivo que se sustituyó en v1.18 no se puede sustituir de nuevo en v2.0**: registra su hardware nuevo como un dispositivo nuevo.
- **Termina o cancela los despliegues de firmware antes de actualizar.** v2.0 no actualiza los dispositivos a los que un despliegue de v1.18 aún no ha llegado, y ese despliegue sigue abierto. Cancélalo e inicia uno nuevo después de actualizar.
- **Deja que terminen los comandos de los dispositivos con HTTP pull antes de actualizar.** v2.0 no entrega un comando que v1.18 puso en cola para un dispositivo del canal HTTP pull, ni acepta la confirmación o la respuesta del dispositivo a ese comando. Deja que los dispositivos recojan y respondan antes sus comandos, o vuelve a enviar los pendientes después de actualizar. Los dispositivos MQTT no se ven afectados.
- **Deja que terminen los ciclos de las campañas antes de actualizar.** Una campaña planifica cada ciclo hasta 36 horas antes. En un ciclo que planificó v1.18, v2.0 omite cada dispositivo al que aún no se ha enviado el comando, con el motivo `DEVICE_REPLACED`. Si ese ciclo debe ejecutarse, elimina la campaña y vuelve a crearla después de actualizar.
- **Después de la actualización, un reintento llega a menos dispositivos.** Al reintentar un lote de comandos o un ciclo de campaña no se incluyen los dispositivos rechazados la primera vez, ni los de un lote o ciclo enviado antes de la actualización. Envía un comando nuevo a esos dispositivos.
- **Si la actualización se detiene en el bloqueo de sustitución,** corrige la causa y vuelve a ejecutar `dcctl upgrade`. El registro indica el paso que falló.
  - **Tiempo de espera agotado de un bloqueo o una conexión:** otra sesión mantiene un bloqueo que necesita la migración, o la base de datos no tiene conexiones libres. El error indica la tabla cuando la base de datos la informa. Finaliza la sesión que bloquea.
  - **El bloqueo no está activo:** falta, está desactivado o se modificó, por ejemplo tras un cambio manual o una restauración. Inicia sesión en la base de datos relacional con las credenciales del Secret `dci-<instance>-rdb-dm-serve`. Si solo se desactivó, ejecuta `ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement;`. Si falta su disparador o su función, o se modificaron, ejecuta `DELETE FROM "device-management".device_management_migrations WHERE id = '20270412000033';` y comprueba que indica exactamente una fila eliminada. La siguiente ejecución de la actualización vuelve a instalar el bloqueo.

## zh-CN

- **请在升级前完成硬件更换。** 在仍运行 v1.18 时，保存新设备的凭据并确认它可以连接。升级会禁用 `replaceDevice`，升级完成后更换功能恢复可用。**在 v1.18 上更换过的设备无法在 v2.0 上再次更换**：请将其新硬件注册为新设备。
- **请在升级前完成或中止固件发布。** v2.0 不会更新 v1.18 的发布尚未到达的设备，该发布会一直处于打开状态。请将其中止，并在升级后启动新的发布。
- **请在升级前让 HTTP 拉取设备的命令执行完毕。** 对于 v1.18 为使用 HTTP 拉取通道的设备排队的命令，v2.0 不会下发，也不接受设备对其的确认或响应。请先让设备取走并答复这些命令，或在升级后重新发送未完成的命令。MQTT 设备不受影响。
- **请在升级前让活动的周期执行完毕。** 活动最多提前 36 小时规划每个周期。对于 v1.18 已规划的周期，v2.0 会跳过其中尚未发送命令的每台设备，原因为 `DEVICE_REPLACED`。如果该周期必须执行，请在升级后删除该活动并重新创建。
- **升级后，重试覆盖的设备会减少。** 重试命令批次或活动周期时，不包含首次被拒绝的设备，也不包含升级前已发送的批次或周期中的设备。请向这些设备发送新命令。
- **如果升级停在更换禁用机制这一步，** 请排除原因后再次运行 `dcctl upgrade`。日志会指出失败的步骤。
  - **锁或连接超时：** 另一个会话持有迁移所需的锁，或数据库没有空闲连接。如果数据库报告了表名，错误信息会指出该表。请终止阻塞的会话。
  - **禁用机制未生效：** 它缺失、已关闭或被改动，例如在手动修改或恢复之后。请使用 Secret `dci-<instance>-rdb-dm-serve` 中的登录账号登录关系型数据库。如果只是被关闭，请执行 `ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement;`。如果其触发器或函数缺失或被改动，请执行 `DELETE FROM "device-management".device_management_migrations WHERE id = '20270412000033';`，并确认其报告恰好删除了一行。下次运行升级时会重新安装该机制。
