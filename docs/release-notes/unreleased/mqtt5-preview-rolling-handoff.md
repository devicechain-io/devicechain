---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **MQTT 5 Preview during rolling upgrades.** When raw uplinks are enabled, workers still running with the old setting leave recently acknowledged raw uplinks queued for workers that can process them. Older device-management pods can still revoke MQTT 3.1.1 sessions while the Preview is enabled. Confirmed tenant deletion removes that tenant's queued uplinks, and delivery retries still enforce ingest ceilings after a refusal.

## es

- **Vista previa de MQTT 5 durante las actualizaciones progresivas.** Al habilitar las publicaciones ascendentes sin procesar, los procesos que aún usan la configuración anterior dejan en cola las publicaciones recién confirmadas para que otros procesos puedan atenderlas. Los pods de device-management de la versión anterior pueden seguir revocando sesiones MQTT 3.1.1 con la vista previa habilitada. La eliminación confirmada de un tenant retira sus publicaciones ascendentes de la cola, y los reintentos siguen aplicando los límites de ingesta tras un rechazo.

## zh-CN

- **MQTT 5 预览版的滚动升级。** 启用原始上行消息后，仍使用旧配置的工作进程会将最近已确认的原始上行消息留在队列中，由能够处理这些消息的工作进程接手。预览版启用期间，旧版 device-management Pod 仍可撤销 MQTT 3.1.1 会话。确认删除租户后，系统会清除该租户队列中的上行消息。消息因触及摄取上限被拒绝后，重新投递时仍会检查该上限。
