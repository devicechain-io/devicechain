---
section: whats-new
order: 712
---

## en

- **A deleted tenant stays deleted.** Both databases keep refusing writes for a retired tenant ID after the deletion completes.
  - Events wait, unacknowledged, while a tenant's state cannot be verified. The new alert `EventPersistenceFenceConflict` tells operators to investigate.
  - During a purge, an LwM2M device that registers again gets `4.03 Forbidden`.
  - A restore stops before the services start if the recovered databases disagree on a deletion. See [Recover the instance](./disaster-recovery.md#recover).

## es

- **Un inquilino eliminado sigue eliminado.** Las dos bases de datos siguen rechazando las escrituras con un ID de inquilino retirado después de que se completa la eliminación.
  - Los eventos esperan, sin confirmarse, mientras no se pueda verificar el estado de un inquilino. La nueva alerta `EventPersistenceFenceConflict` avisa al operador para que investigue.
  - Durante una purga, un dispositivo LwM2M que se vuelve a registrar recibe `4.03 Forbidden`.
  - Una restauración se detiene antes de iniciar los servicios si las bases de datos recuperadas no coinciden sobre una eliminación. Consulta [Recuperar la instancia](./disaster-recovery.md#recover).

## zh-CN

- **已删除的租户保持删除状态。** 删除完成后，两个数据库仍会拒绝使用已停用租户 ID 的写入。
  - 当无法核实租户状态时，事件会等待且不予确认。新告警 `EventPersistenceFenceConflict` 会通知运维人员排查。
  - 在清除期间，重新注册的 LwM2M 设备会收到 `4.03 Forbidden`。
  - 如果恢复后的数据库对某个删除的记录不一致，恢复会在启动服务之前停止。参见[恢复实例](./disaster-recovery.md#recover)。
