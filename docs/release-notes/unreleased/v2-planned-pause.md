---
section: before-upgrade
order: 1
---

## en

- **The upgrade from v1.18 to v2.0 stops the instance for a while.** `dcctl upgrade` shows the plan and asks you to accept it. In a script, pass `--accept-major-pause`. It then stops every service of the instance, moves the databases to v2.0 and starts the v2.0 services. The API and the Console are unavailable until it finishes. Later upgrades within v2 stay rolling.
  - **Take a backup of both databases first**, and check that you can restore it. There is no way back to v1.18 without one.
  - **Telemetry sent during the pause may not be stored.** HTTP, LoRaWAN, LwM2M, Sparkplug and external MQTT messages are not accepted. MQTT messages from devices are kept only as far as the broker's buffer holds them, and devices may be unable to connect. Choose a quiet time, and let devices send again afterwards if they can.
  - **If the upgrade is interrupted, run the same command again** with the same options. If it stopped before the v2.0 services were submitted, dcctl either continues or returns the instance to v1.18. After that it only continues. If an earlier run still holds the cluster or left an unfinished Helm revision, dcctl prints the command to run first.

## es

- **La actualización de v1.18 a v2.0 detiene la instancia durante un tiempo.** `dcctl upgrade` muestra el plan y le pide que lo acepte. En un script, use `--accept-major-pause`. Después detiene todos los servicios de la instancia, lleva las bases de datos a v2.0 e inicia los servicios de v2.0. La API y la consola no están disponibles hasta que termina. Las actualizaciones posteriores dentro de v2 siguen siendo graduales.
  - **Haga antes una copia de seguridad de las dos bases de datos** y compruebe que puede restaurarla. Sin ella no hay forma de volver a v1.18.
  - **Es posible que la telemetría enviada durante la pausa no se almacene.** No se aceptan mensajes de HTTP, LoRaWAN, LwM2M, Sparkplug ni MQTT externo. Los mensajes MQTT de los dispositivos se conservan solo mientras quepan en el búfer del broker, y puede que los dispositivos no logren conectarse. Elija un momento de poca actividad y, si es posible, haga que los dispositivos vuelvan a enviar los datos después.
  - **Si la actualización se interrumpe, ejecute de nuevo el mismo comando** con las mismas opciones. Si se detuvo antes de enviar los servicios de v2.0, dcctl continúa o devuelve la instancia a v1.18. A partir de ese punto solo continúa. Si una ejecución anterior todavía retiene el clúster o dejó una revisión de Helm sin terminar, dcctl muestra el comando que debe ejecutar primero.

## zh-CN

- **从 v1.18 升级到 v2.0 会使实例停止一段时间。** `dcctl upgrade` 会显示计划并请您确认。在脚本中请使用 `--accept-major-pause`。随后它会停止该实例的所有服务，将数据库迁移到 v2.0，并启动 v2.0 服务。完成之前，API 和控制台不可用。之后 v2 内的升级仍为滚动升级。
  - **请先备份两个数据库**，并确认备份可以恢复。没有备份就无法回到 v1.18。
  - **暂停期间发送的遥测数据可能不会被存储。** HTTP、LoRaWAN、LwM2M、Sparkplug 和外部 MQTT 消息不会被接收。设备的 MQTT 消息仅在代理缓冲区容量允许时保留，设备也可能无法连接。请选择业务较少的时段，并尽可能让设备在升级后重新发送数据。
  - **如果升级中断，请使用相同的选项再次运行同一命令。** 如果中断发生在提交 v2.0 服务之前，dcctl 会继续升级或将实例恢复到 v1.18。在此之后只会继续升级。如果之前的运行仍占用集群，或留下了未完成的 Helm 修订版本，dcctl 会显示需要先运行的命令。
