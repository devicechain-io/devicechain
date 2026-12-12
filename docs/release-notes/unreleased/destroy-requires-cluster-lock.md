---
section: before-upgrade
---

## en

- **`dcctl destroy` now requires the cluster lock.** If the cluster is unreachable or another operation holds the lock, deletion stops. Restore access or wait for the operation to finish, then rerun `dcctl destroy`. Before reclaiming an abandoned lock, stop all older `dcctl` processes that could still write to the cluster.

## es

- **`dcctl destroy` ahora requiere el bloqueo del clúster.** Si no se puede acceder al clúster o si otra operación mantiene el bloqueo, la eliminación se detiene. Restablece el acceso o espera a que termine la operación y vuelve a ejecutar `dcctl destroy`. Antes de recuperar un bloqueo abandonado, detén todos los procesos de versiones anteriores de `dcctl` que aún puedan escribir en el clúster.

## zh-CN

- **`dcctl destroy` 现在必须先取得集群锁。** 如果无法访问集群或其他操作持有锁，删除操作就会停止。请恢复集群访问或等待其他操作完成，然后重新运行 `dcctl destroy`。回收遗留的锁之前，请先停止所有仍可能写入集群的旧版 `dcctl` 进程。
