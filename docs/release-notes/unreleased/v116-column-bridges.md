---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Rolling upgrade of device state and notification policies.** Upgrade in place from v1.15 using the normal rolling procedure. Before the v1.16 services start serving, their database migrations install two-way synchronization and copy existing inactivity alarm timestamps and notification policy device-type tokens into replacement columns. The device-state migration takes row locks in the same order as v1.15 replicas, so the two cannot deadlock. It waits up to about two minutes for rows that v1.15 replicas are writing at that moment, and fails the upgrade attempt if they stay locked. During the rollout, writes by either version are visible to the other, including clears. The deprecated GraphQL fields keep working exactly as before: `DeviceState.inactivityAlarmTime` and `DeviceState.inactivityTimeout` return the same values, and `NotificationPolicy.deviceTypeToken` and the `deviceTypeToken` policy search filter behave as they did in v1.15. Leave the legacy columns and synchronization triggers in place. A later major release can remove them after all replicas that use the legacy columns have been replaced.

## es

- **Actualización progresiva del estado de los dispositivos y de las políticas de notificación.** Actualice desde v1.15 sin reinstalar, mediante el procedimiento progresivo habitual. Antes de que los servicios de v1.16 empiecen a atender solicitudes, sus migraciones de base de datos instalan la sincronización bidireccional y copian a columnas de reemplazo las marcas de tiempo de las alarmas de inactividad y los tokens de tipo de dispositivo de las políticas de notificación. La migración del estado de los dispositivos bloquea las filas en el mismo orden que las réplicas de v1.15, de modo que ambas no pueden quedar en interbloqueo. Espera hasta unos dos minutos a las filas que las réplicas de v1.15 están escribiendo en ese momento, y hace fallar el intento de actualización si siguen bloqueadas. Durante la actualización, cada versión ve las escrituras de la otra, incluidos los valores que se borran. Los campos de GraphQL desaprobados siguen funcionando exactamente igual: `DeviceState.inactivityAlarmTime` y `DeviceState.inactivityTimeout` devuelven los mismos valores, y `NotificationPolicy.deviceTypeToken` y el filtro de búsqueda de políticas `deviceTypeToken` se comportan como en v1.15. Mantenga las columnas antiguas y los disparadores de sincronización. Una versión principal posterior podrá retirarlos una vez reemplazadas todas las réplicas que usan las columnas antiguas.

## zh-CN

- **设备状态和通知策略的滚动升级。** 请按常规滚动升级流程从 v1.15 原地升级。v1.16 服务开始提供服务前，数据库迁移会安装双向同步，并将已有的设备不活动告警时间和通知策略的设备类型令牌复制到替代列。设备状态迁移按与 v1.15 副本相同的顺序加行锁，因此二者不会互相死锁。对于 v1.15 副本此刻正在写入的行，设备状态迁移最多等待约两分钟；若这些行仍被锁定，本次升级尝试失败。升级期间，任一版本写入或清空的值对另一版本均可见。已弃用的 GraphQL 字段继续完全按原样工作：`DeviceState.inactivityAlarmTime` 和 `DeviceState.inactivityTimeout` 返回相同的值，`NotificationPolicy.deviceTypeToken` 和策略搜索过滤条件 `deviceTypeToken` 的行为与 v1.15 相同。请保留旧列和同步触发器。所有使用旧列的副本都已替换后，后续主版本才可移除它们。
