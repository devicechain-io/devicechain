---
section: before-upgrade
---

## en

- **A first install with more than one device-management replica no longer hangs at startup.** In v1.14 and earlier, two service pods starting together could each wait for the other forever: one pod holds the schema migration lock and builds an index without blocking writes, which waits for every older open statement in the database, including the other pod's wait for that same lock. The pods then restarted on their startup probe again and again, and a fresh high-availability install of v1.14 could show device-management pods crash-looping. A pod now waits for the migration lock by retrying without holding a statement open, so the index build never waits on it. A pod of this release that holds the lock also cancels a pod of an earlier release that is holding up its index build that way; that older pod restarts once and then finds the migration done, so no action is needed during the upgrade. **On v1.14**, if device-management pods crash-loop on a first install, scale device-management to 1 replica until its migration completes and the pod is ready, then scale it back up.

## es

- **Una primera instalación con más de una réplica de device-management ya no se bloquea al arrancar.** En v1.14 y versiones anteriores, dos pods de un servicio que arrancaban a la vez podían quedarse esperando el uno al otro para siempre: un pod tiene el bloqueo de migración del esquema y construye un índice sin bloquear escrituras, lo que espera a toda sentencia abierta más antigua de la base de datos, incluida la espera del otro pod por ese mismo bloqueo. Los pods se reiniciaban entonces una y otra vez por su sonda de arranque, y una instalación nueva de alta disponibilidad de v1.14 podía mostrar los pods de device-management en un bucle de reinicios. Ahora un pod espera el bloqueo de migración reintentando sin mantener ninguna sentencia abierta, así que la construcción del índice nunca lo espera. Un pod de esta versión que tiene el bloqueo también cancela a un pod de una versión anterior que esté frenando así la construcción de su índice; ese pod antiguo se reinicia una vez y encuentra la migración terminada, por lo que no hace falta hacer nada durante la actualización. **En v1.14**, si los pods de device-management entran en un bucle de reinicios en una primera instalación, escala device-management a 1 réplica hasta que su migración termine y el pod esté listo, y después vuelve a escalarlo.

## zh-CN

- **首次安装时如有多个 device-management 副本，启动不再挂起。** 在 v1.14 及更早版本中，同时启动的两个服务 pod 可能永远互相等待：一个 pod 持有模式迁移锁并以不阻塞写入的方式构建索引，而该构建会等待数据库中所有更早的未结束语句，其中包括另一个 pod 对同一把锁的等待。随后这些 pod 会因启动探针反复重启，全新的 v1.14 高可用安装可能出现 device-management pod 持续崩溃重启。现在 pod 以不保持任何未结束语句的重试方式等待迁移锁，因此索引构建永远不会等待它。持有该锁的本版本 pod 还会取消以这种方式拖住其索引构建的旧版本 pod；该旧 pod 重启一次后即会发现迁移已完成，因此升级期间无需任何操作。**在 v1.14 上**，如果首次安装时 device-management pod 持续崩溃重启，请将 device-management 缩容到 1 个副本，直到其迁移完成且 pod 就绪，然后再扩容回去。
