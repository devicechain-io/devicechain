---
section: before-upgrade
---

## en

- **Stop older `dcctl` processes before reclaiming the cluster lock.** An older process can resume dropping an area's database login, replace credentials created by the new holder, or overwrite alert routing. The updated CLI checks the lock before each of these writes, creates area credentials only when absent, and refuses conflicting changes to the Alertmanager Secret or an Instance's routing annotation. A request already in flight can still finish.

## es

- **Detén los procesos de versiones anteriores de `dcctl` antes de recuperar el bloqueo del clúster.** Un proceso anterior puede reanudar la eliminación del usuario de base de datos de un área, sustituir las credenciales creadas por el nuevo titular del bloqueo o sobrescribir el enrutamiento de alertas. La nueva versión comprueba el bloqueo antes de cada escritura, crea las credenciales del área solo si faltan y rechaza los cambios en conflicto al Secret de Alertmanager o a la anotación de enrutamiento de una Instance. Una solicitud ya en curso puede completarse.

## zh-CN

- **重新获取集群锁之前，请先停止旧版 `dcctl` 进程。** 旧进程恢复后仍可能继续删除功能区的数据库登录角色、替换新持锁者创建的凭据或覆盖告警路由。新版命令行工具在每次执行这些写入操作前都会检查集群锁，仅在功能区凭据不存在时才创建凭据，并拒绝与其他写入冲突的 Alertmanager Secret 或 Instance 路由注解更新。已发出的请求仍可能完成。
