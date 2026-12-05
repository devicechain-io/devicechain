---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Rollout fence status.** Use `dcctl rollout-fence status --instance ID` to inspect protocol floors, process evidence, and blockers for each area's next level. Use `--output json` or `-o json` for machine-readable output with stable reason codes and separate messages. Status exits with 0 on success, 1 on an operational failure, and 2 on invalid arguments. The rollout fence is a Preview and is dormant in this release: no feature reads a protocol floor yet, and the command that raises a floor is hidden. Instances keep running exactly as before, and pods from the previous release run unchanged beside it: `dcctl install` and `dcctl upgrade` create the fence's logins but nothing in the instance database. The first raise creates the fence's tables and database routines, once no pod of the previous release remains. Until then, status reports the fence as not activated.

## es

- **Estado de la barrera de despliegue.** Usa `dcctl rollout-fence status --instance ID` para consultar los niveles mínimos de protocolo, las pruebas de los procesos y los bloqueos del siguiente nivel de cada área. Usa `--output json` o `-o json` para obtener códigos de motivo estables y mensajes separados en formato JSON. El comando devuelve 0 si tiene éxito, 1 si hay un fallo operativo y 2 si los argumentos no son válidos. La barrera de despliegue es una vista previa y está inactiva en esta versión: ninguna función lee todavía un nivel mínimo de protocolo y el comando que lo eleva está oculto. Las instancias siguen funcionando exactamente igual y los pods de la versión anterior se ejecutan sin cambios junto a ella: `dcctl install` y `dcctl upgrade` crean los usuarios de la barrera, pero nada en la base de datos de la instancia. La primera elevación crea las tablas y las rutinas de base de datos de la barrera, cuando ya no queda ningún pod de la versión anterior. Hasta entonces, el estado indica que la barrera no está activada.

## zh-CN

- **滚动部署屏障状态。** 使用 `dcctl rollout-fence status --instance ID` 查看各功能区的协议最低级别、进程证据和升至下一级的阻碍。使用 `--output json` 或 `-o json` 获取 JSON 输出，其中提供稳定的原因代码和独立的消息字段。命令成功时退出码为 0，操作失败时为 1，参数无效时为 2。滚动部署屏障为预览功能，在本版本中处于休眠状态：目前没有任何功能读取协议最低级别，提升最低级别的命令处于隐藏状态。实例的运行方式与之前完全相同，上一版本的 Pod 可在其旁边照常运行：`dcctl install` 和 `dcctl upgrade` 只创建屏障的数据库账号，不会在实例数据库中创建任何对象。首次提升时才会创建屏障的表和数据库例程，且前提是已不再有上一版本的 Pod。在此之前，状态命令会显示屏障尚未激活。
