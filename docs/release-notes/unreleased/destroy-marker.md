---
section: whats-new
---

## en

- **Concurrent `dcctl destroy` runs.** When two runs target the same instance on one machine, the run refused by the cluster lock now leaves the other run’s local marker intact. If teardown stops partway through, the marker continues to block bootstrap and upgrade.

## es

- **Ejecuciones simultáneas de `dcctl destroy`.** Cuando dos ejecuciones en la misma máquina apuntan a la misma instancia, la que no obtiene el bloqueo del clúster ya no borra el marcador local de la otra. Si el desmantelamiento se interrumpe, el marcador sigue impidiendo la inicialización y la actualización.

## zh-CN

- **并发运行 `dcctl destroy`。** 在同一台机器上对同一实例同时执行两次销毁操作时，因集群锁被占用而遭拒的进程不再删除另一进程的本地标记。如果销毁中断，该标记会继续阻止初始化和升级。
