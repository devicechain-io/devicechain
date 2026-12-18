---
section: before-upgrade
---

## en

- **Check executor requests before maintenance.** The executor still runs no actions. `dcctl destroy`, upgrades, area changes and manual release or reclaim now stop for conflicting operations, even without enrollment. Grant operators permission to list InstanceOperations and read the `dcctl-infra-custody` ConfigMap in the operator namespace. If the target owns infrastructure state, use the matching release to hand it back first. `dcctl executor unenroll --force` can refuse only unstarted protocol 1 or 2 requests. If the executor is gone, follow `dcctl executor unenroll --help` to verify all work has stopped and recover safely.

## es

- **Revise las solicitudes del ejecutor antes del mantenimiento.** El ejecutor sigue sin ejecutar acciones. `dcctl destroy`, las actualizaciones, los cambios de área y la liberación o recuperación manual se detienen si hay operaciones incompatibles, incluso sin inscripción. Conceda a los operadores permiso para listar los recursos InstanceOperation y leer el ConfigMap `dcctl-infra-custody` en el espacio de nombres del operador. Si el destino controla el estado de la infraestructura, use la versión correspondiente para devolver el control primero. `dcctl executor unenroll --force` solo puede rechazar solicitudes de los protocolos 1 o 2 que aún no se hayan iniciado. Si el ejecutor ya no existe, siga las instrucciones de `dcctl executor unenroll --help` para verificar que todo se haya detenido y realizar la recuperación de forma segura.

## zh-CN

- **维护前请检查执行器请求。** 执行器仍不会执行任何操作。即使执行器未注册，遇到冲突的操作时，`dcctl destroy`、升级、功能区变更、手动释放实例声明和收回锁都会停止。请授予运维人员列出 InstanceOperation 资源和读取 Operator 命名空间中 `dcctl-infra-custody` ConfigMap 的权限。如果目标端托管基础设施状态，请先使用对应版本交还控制权。`dcctl executor unenroll --force` 只能拒绝尚未开始的协议 1 或 2 请求。如果执行器已不存在，请按照 `dcctl executor unenroll --help` 的说明确认所有工作均已停止，再安全恢复。
