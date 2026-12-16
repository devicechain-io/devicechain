---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Allow for a pause in alarm notifications.** In v1.17, `dcctl upgrade` and Helm use `Recreate` for `notification-management` even if you selected `RollingUpdate`. All old replicas stop before the new ones change the database, so in-flight deliveries can finish recording escalation and throttling state. Delivery and reminders pause during replacement. The new replicas resume from the last acknowledged alarm, subject to stream retention. If the upgrade stalls, resolve the failure and retry promptly. Keep the durable consumer intact.

## es

- **Prevé una pausa en las notificaciones de alarmas.** En v1.17, `dcctl upgrade` y Helm usan `Recreate` para `notification-management` aunque hayas elegido `RollingUpdate`. Todas las réplicas anteriores se detienen antes de que las nuevas modifiquen la base de datos. Así, los envíos en curso pueden terminar de registrar el estado de escalado y limitación de frecuencia. Los envíos y recordatorios se interrumpen durante el reemplazo. Las nuevas réplicas reanudan el procesamiento desde la última alarma confirmada, dentro del plazo de retención del flujo. Si la actualización se bloquea, corrige el fallo y vuelve a intentarlo cuanto antes. Conserva el consumidor duradero.

## zh-CN

- **请预留告警通知暂停的时间。** 在 v1.17 中，即使选择了 `RollingUpdate`，`dcctl upgrade` 和 Helm 也会对 `notification-management` 使用 `Recreate`。所有旧副本都会在新副本更改数据库之前停止，让正在发送的通知有时间完成升级提醒和限流状态的记录。更换副本期间，通知和提醒会暂停。新副本从上次确认的告警处继续处理，前提是消息仍在流的保留期内。如果升级停滞，请排除故障并尽快重试。请保留原有的持久消费者。
