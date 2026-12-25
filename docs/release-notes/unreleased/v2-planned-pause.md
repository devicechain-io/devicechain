---
section: before-upgrade
order: 1
---

## en

- **The upgrade from v1.18 to v2.0 is a planned pause: the whole instance stops.** `dcctl upgrade` shows the plan and asks you to accept it. In a script, pass `--accept-major-pause`. It then stops every service of the instance, moves the databases to v2.0 and starts the v2.0 services. The API and the Console are unavailable until it finishes. How long that takes depends on the size of your databases. Later upgrades within v2 stay rolling. Work in this order:
  1. **While still on v1.18, finish the preparations in this section**: Instance storage, the Gateway, OAuth scopes, `read committed` and hardware replacements.
  2. **Take a backup of both databases**, the relational store and the event store, and check that you can restore it. Keep the root key escrow and your values file with it. There is no way back to v1.18 without them. See [Disaster recovery](./disaster-recovery.md#two-tiers).
  3. **Run `dcctl install` with the v2.0 `dcctl`**, once for the cluster.
  4. **Run `dcctl upgrade <provider> <instance>`** for each instance. Add `--dry-run` first to see the plan without changing anything.
- **Telemetry sent during the pause may not be stored.** HTTP, LoRaWAN, LwM2M, Sparkplug and external MQTT messages are not accepted. MQTT messages from devices are kept only in the broker's limited buffer. Even acknowledged messages can be lost if it fills up or the broker changes its leader, and devices may be unable to connect. Choose a quiet time, and let devices send again afterwards if they can.
- **Clear what would stop the pause from starting.** The upgrade refuses, and leaves the instance on v1.18, if it finds your own workloads in the instance's namespace, a database session of your own, a paused Deployment, or a replica count of `0` in your values.
- **If the upgrade is interrupted, run the same command again** with the same options. If it stopped before the database migration began, dcctl either continues or returns the instance to v1.18. After that it only continues. If an earlier run still holds the cluster or left an unfinished Helm revision, dcctl prints the command to run first.
- **If you upgrade with Helm directly, the pause is yours to make.** The chart neither stops the v1.18 services nor creates the database logins v2.0 needs. Back up both databases, scale every v1.18 service to zero and wait for the pods to end before you run `helm upgrade`: v1.18 services cannot write to a v2.0 database. Create the logins and their Secrets first, as the `instance.areaDatabaseSecrets` settings in the [chart README](https://github.com/devicechain-io/devicechain/blob/main/deploy/helm/devicechain/README.md) describe.

## es

- **La actualización de v1.18 a v2.0 es una pausa planificada: toda la instancia se detiene.** `dcctl upgrade` muestra el plan y te pide que lo aceptes. En un script, usa `--accept-major-pause`. Después detiene todos los servicios de la instancia, lleva las bases de datos a v2.0 e inicia los servicios de v2.0. La API y la consola no están disponibles hasta que termina. La duración depende del tamaño de tus bases de datos. Las actualizaciones posteriores dentro de v2 siguen siendo graduales. Sigue este orden:
  1. **Mientras sigas en v1.18, termina los preparativos de esta sección**: el almacenamiento de Instance, el Gateway, los ámbitos de OAuth, `read committed` y las sustituciones de hardware.
  2. **Haz una copia de seguridad de las dos bases de datos**, la relacional y la de eventos, y comprueba que puedes restaurarla. Guarda con ella la copia de custodia de la clave raíz y tu archivo de valores. Sin ellos no hay forma de volver a v1.18. Consulta [Recuperación ante desastres](./disaster-recovery.md#two-tiers).
  3. **Ejecuta `dcctl install` con el `dcctl` de v2.0**, una vez para el clúster.
  4. **Ejecuta `dcctl upgrade <provider> <instance>`** para cada instancia. Añade antes `--dry-run` para ver el plan sin cambiar nada.
- **Es posible que la telemetría enviada durante la pausa no se almacene.** No se aceptan mensajes de HTTP, LoRaWAN, LwM2M, Sparkplug ni MQTT externo. Los mensajes MQTT de los dispositivos se conservan solo en el búfer limitado del broker. Incluso los mensajes confirmados se pueden perder si se llena o si el broker cambia de líder, y puede que los dispositivos no logren conectarse. Elige un momento de poca actividad y, si es posible, haz que los dispositivos vuelvan a enviar los datos después.
- **Retira lo que impediría iniciar la pausa.** La actualización se niega a continuar y deja la instancia en v1.18 si encuentra cargas de trabajo tuyas en el espacio de nombres de la instancia, una sesión tuya en la base de datos, un Deployment en pausa o un número de réplicas `0` en tus valores.
- **Si la actualización se interrumpe, ejecuta de nuevo el mismo comando** con las mismas opciones. Si se detuvo antes de que empezara la migración de las bases de datos, dcctl continúa o devuelve la instancia a v1.18. A partir de ese punto solo continúa. Si una ejecución anterior todavía retiene el clúster o dejó una revisión de Helm sin terminar, dcctl muestra el comando que debes ejecutar primero.
- **Si actualizas directamente con Helm, la pausa corre de tu cuenta.** El chart no detiene los servicios de v1.18 ni crea los inicios de sesión de base de datos que necesita v2.0. Haz una copia de seguridad de las dos bases de datos, reduce a cero todos los servicios de v1.18 y espera a que terminen los pods antes de ejecutar `helm upgrade`: los servicios de v1.18 no pueden escribir en una base de datos de v2.0. Crea antes los inicios de sesión y sus Secrets, como describen los ajustes `instance.areaDatabaseSecrets` en el [README del chart](https://github.com/devicechain-io/devicechain/blob/main/deploy/helm/devicechain/README.md).

## zh-CN

- **从 v1.18 升级到 v2.0 是一次计划内停机：整个实例都会停止。** `dcctl upgrade` 会显示计划并请你确认。在脚本中请使用 `--accept-major-pause`。随后它会停止该实例的所有服务，将数据库迁移到 v2.0，并启动 v2.0 服务。完成之前，API 和控制台不可用。所需时间取决于数据库的大小。之后 v2 内的升级仍为滚动升级。请按以下顺序操作：
  1. **在仍运行 v1.18 时，完成本节中的准备工作**：Instance 存储、Gateway、OAuth 作用域、`read committed` 和硬件更换。
  2. **备份两个数据库**（关系型存储和事件存储），并确认备份可以恢复。请将根密钥托管文件和 values 文件与备份一起保存。没有它们就无法回到 v1.18。参见[灾难恢复](./disaster-recovery.md#two-tiers)。
  3. **使用 v2.0 的 `dcctl` 运行 `dcctl install`**，每个集群一次。
  4. **对每个实例运行 `dcctl upgrade <provider> <instance>`。** 可先加上 `--dry-run` 查看计划，此时不会做任何更改。
- **停机期间发送的遥测数据可能不会被存储。** HTTP、LoRaWAN、LwM2M、Sparkplug 和外部 MQTT 消息不会被接收。设备的 MQTT 消息仅保留在消息代理容量有限的缓冲区中。如果缓冲区已满或消息代理更换领导者，即使是已确认的消息也可能丢失，设备也可能无法连接。请选择业务较少的时段，并尽可能让设备在升级后重新发送数据。
- **清除会阻止停机开始的因素。** 如果发现实例命名空间中有你自己的工作负载、有你自己的数据库会话、有已暂停的 Deployment，或 values 中的副本数为 `0`，升级会拒绝执行，并让实例保持在 v1.18。
- **如果升级中断，请使用相同的选项再次运行同一命令。** 如果中断发生在数据库迁移开始之前，dcctl 会继续升级或将实例恢复到 v1.18。在此之后只会继续升级。如果之前的运行仍占用集群，或留下了未完成的 Helm 修订版本，dcctl 会显示需要先运行的命令。
- **如果直接使用 Helm 升级，则需要你自行停机。** Chart 既不会停止 v1.18 服务，也不会创建 v2.0 所需的数据库登录账号。运行 `helm upgrade` 之前，请备份两个数据库，将所有 v1.18 服务缩减到零，并等待 Pod 全部退出：v1.18 服务无法写入 v2.0 数据库。请先创建这些登录账号及其 Secret，具体见 [Chart README](https://github.com/devicechain-io/devicechain/blob/main/deploy/helm/devicechain/README.md) 中的 `instance.areaDatabaseSecrets` 设置。
