---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Switch failed-event replay on in an upgrade of its own, after every pod runs v1.12.** `dcctl upgrade` refuses to switch `infrastructure.messaging.failedEventReplay` on while pods of an earlier release still run, and the chart refuses it in the upgrade that moves event-management from an earlier release. The first upgrade that switches it on replaces the event-management pods with a Recreate rollout, so expect a brief pause in event persistence. Later upgrades, and device-management always, roll normally. Live ingest never waits for replay: the ingest services admit readings on their own and report what they admitted, and replay spends only what is left of the tenant's limit. A replay problem, such as a configuration that disagrees with the chart's `failedEventReplayEnabled` or a missing replay login, turns replay off with the `FailedEventReplayUnavailable` alert and leaves every service running.

## es

- **Activa la reproducción de eventos fallidos en una actualización propia, cuando todos los pods ejecuten v1.12.** `dcctl upgrade` se niega a activar `infrastructure.messaging.failedEventReplay` mientras sigan ejecutándose pods de una versión anterior, y el chart la rechaza en la actualización que mueve event-management desde una versión anterior. La primera actualización que la activa sustituye los pods de event-management con un despliegue Recreate, así que habrá una breve pausa en la persistencia de eventos. Las actualizaciones posteriores, y device-management siempre, se despliegan de forma gradual. La ingesta en directo nunca espera a la reproducción: los servicios de ingesta admiten las lecturas por su cuenta e informan de lo que han admitido, y la reproducción solo usa lo que queda del límite del inquilino. Un problema de la reproducción, como una configuración que no coincide con `failedEventReplayEnabled` del chart o una cuenta de reproducción que falta, desactiva la reproducción con la alerta `FailedEventReplayUnavailable` y deja todos los servicios en marcha.

## zh-CN

- **请在所有 Pod 都运行 v1.12 之后，通过一次单独的升级启用失败事件重放。** 只要仍有更早版本的 Pod 在运行，`dcctl upgrade` 就会拒绝启用 `infrastructure.messaging.failedEventReplay`；在将 event-management 从更早版本升级的那次升级中，Chart 也会拒绝启用。首次启用的升级会以 Recreate 方式替换 event-management 的 Pod，因此事件持久化会短暂停顿。之后的升级都以滚动方式进行，device-management 则始终以滚动方式更新。实时摄入从不等待重放：摄入服务自行接收读数并报告接收数量，重放只使用租户上限中剩余的部分。重放出现问题时（例如配置与 Chart 的 `failedEventReplayEnabled` 不一致，或缺少重放账号），只会关闭重放并触发 `FailedEventReplayUnavailable` 告警，所有服务都会继续运行。
