---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Allow for a pause in alarm notifications.** From v1.17, `dcctl upgrade` and Helm always roll `notification-management` out with `Recreate`, even if you selected `RollingUpdate` or run several replicas, on this upgrade and on every later rollout of that area. All old replicas stop before a new one changes the database, so deliveries in flight get their shutdown time to record escalation and throttling state. Delivery, reminders and the area's API pause during the replacement. The new replicas then process the alarms left pending, within the stream's retention and redelivery limits. If an old pod is stuck terminating, confirm its process has exited before you force-delete it. If the upgrade stalls, resolve the failure and roll forward; do not use `helm rollback` or `--atomic`, which would bring back the old rollout settings. A `notification-management` pod started outside the chart must set `DC_NOTIFICATION_ROLLOUT=Recreate` to start; set it only when no other copy of the service is running.

## es

- **Prevé una pausa en las notificaciones de alarmas.** Desde v1.17, `dcctl upgrade` y Helm despliegan siempre `notification-management` con `Recreate`, aunque hayas elegido `RollingUpdate` o ejecutes varias réplicas, tanto en esta actualización como en cada despliegue posterior de esa área. Todas las réplicas anteriores se detienen antes de que una nueva modifique la base de datos, de modo que los envíos en curso disponen de su tiempo de apagado para registrar el estado de escalado y de limitación de frecuencia. Los envíos, los recordatorios y la API del área se interrumpen durante el reemplazo. Después, las nuevas réplicas procesan las alarmas pendientes, dentro de los límites de retención y reentrega del flujo. Si un pod antiguo se queda en estado de terminación, confirma que su proceso ha terminado antes de forzar su eliminación. Si la actualización se bloquea, corrige el fallo y sigue hacia delante; no uses `helm rollback` ni `--atomic`, que restaurarían la configuración de despliegue anterior. Un pod de `notification-management` iniciado fuera del chart debe fijar `DC_NOTIFICATION_ROLLOUT=Recreate` para arrancar; fíjala solo cuando no haya otra copia del servicio en ejecución.

## zh-CN

- **请预留告警通知暂停的时间。** 从 v1.17 起，即使选择了 `RollingUpdate` 或运行多个副本，`dcctl upgrade` 和 Helm 也总是以 `Recreate` 方式发布 `notification-management`，本次升级及此后该区域的每次发布均如此。所有旧副本都会在新副本更改数据库之前停止，正在发送的通知可在关闭期间完成升级提醒和限流状态的记录。更换副本期间，通知、提醒和该区域的 API 都会暂停。之后，新副本会在流的保留和重投递限制范围内处理积压的告警。如果旧 Pod 卡在终止状态，请先确认其进程已退出，再强制删除。如果升级停滞，请排除故障并继续向前升级；不要使用 `helm rollback` 或 `--atomic`，它们会恢复旧的发布设置。在 Chart 之外启动的 `notification-management` Pod 必须设置 `DC_NOTIFICATION_ROLLOUT=Recreate` 才能启动；仅当没有其他该服务副本在运行时才设置它。
