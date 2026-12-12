---
section: whats-new
---

## en

- More of dcctl's writes now stop when another operator takes over the cluster lock. This covers the database drop in `dcctl destroy`, the rollout fence's database setup, and a bootstrap that waited for another instance's admission to the shared database. A takeover during a failed upgrade's final stamp is now reported alongside the rollout error. A routine operator status update between reading the instance and recording the outcome no longer leaves a successful upgrade marked as upgrading: the outcome is read again and recorded. When a credentials Secret could not be removed because it changed, the warning now gives only the dcctl command to run again, never a delete by name.

## es

- Más escrituras de dcctl se detienen ahora cuando otro operador toma el bloqueo del clúster. Esto abarca la eliminación de la base de datos en `dcctl destroy`, la preparación de la base de datos de la barrera de despliegue y un arranque que esperó la admisión de otra instancia en la base de datos compartida. Si se pierde el bloqueo durante el registro final de una actualización fallida, ahora se informa junto con el error del despliegue. Una actualización de estado rutinaria del operador entre la lectura de la instancia y el registro del resultado ya no deja una actualización correcta marcada como en curso: el resultado se vuelve a leer y se registra. Cuando no se pudo eliminar un Secret de credenciales porque había cambiado, el aviso indica solo el comando de dcctl que hay que volver a ejecutar, nunca una eliminación por nombre.

## zh-CN

- 当其他操作员接管集群锁时，dcctl 现在会停止更多写入操作，包括 `dcctl destroy` 中的数据库删除、发布栅栏的数据库设置，以及在共享数据库上等待其他实例准入的引导过程。升级失败后在写入最终状态时若锁被接管，现在会与发布错误一并报告。在读取实例与记录结果之间，如果操作员进行了例行状态更新，成功的升级不会再停留在“升级中”状态：结果会重新读取并记录。当凭据 Secret 因已发生变化而无法删除时，警告现在只给出需要重新运行的 dcctl 命令，不再建议按名称删除。
