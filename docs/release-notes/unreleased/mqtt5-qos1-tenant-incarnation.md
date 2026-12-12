---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **User-management's `tenantGovernance` adds an `incarnation` field.** It is the tenant's creation time, so it changes when a tenant token is reused. Device-management reads it to tag MQTT 5 Preview sessions that may later be offered QoS 1 uplinks. QoS 1 stays off in every shipped profile. While user-management pods from the previous release are still running, the field may be missing; affected devices connect with QoS 0 only.
- **MQTT 5 Preview process configuration.** The `dc-mqtt5-frontend` listener reads `DC_MQTT5_PREVIEW_GENERATION` and `DC_MQTT5_LISTENER_PASSWORD` for QoS 1. The event-sources handoff reads the same generation and its own `DC_MQTT5_WORKER_PASSWORD` and `DC_MQTT5_HANDOFF_APP_PASSWORD`. If any of a process's settings is supplied, that process refuses to start unless its full set is present and the generation is a positive integer without leading zeros. Leave these settings unset to keep the listener at QoS 0 and the handoff off.

## es

- **`tenantGovernance` de user-management añade el campo `incarnation`.** Es la hora de creación del tenant, así que cambia cuando se reutiliza un token de tenant. Device-management lo lee para marcar las sesiones de la vista previa de MQTT 5 a las que más adelante se podrían ofrecer envíos QoS 1. QoS 1 sigue desactivado en todos los perfiles publicados. Mientras sigan en ejecución pods de user-management de la versión anterior, el campo puede faltar; los dispositivos afectados se conectan solo con QoS 0.
- **Configuración de los procesos de la vista previa de MQTT 5.** El receptor `dc-mqtt5-frontend` lee `DC_MQTT5_PREVIEW_GENERATION` y `DC_MQTT5_LISTENER_PASSWORD` para QoS 1. El proceso de transferencia de event-sources lee la misma generación y sus propias contraseñas, `DC_MQTT5_WORKER_PASSWORD` y `DC_MQTT5_HANDOFF_APP_PASSWORD`. Si se configura alguna de las variables de un proceso, este solo arranca si están todas las que necesita y la generación es un entero positivo sin ceros a la izquierda. Deje estas variables sin configurar para que el receptor siga en QoS 0 y la transferencia permanezca desactivada.

## zh-CN

- **user-management 的 `tenantGovernance` 新增 `incarnation` 字段。** 它是租户的创建时间，因此在租户令牌被重新使用时会改变。device-management 读取它，用于标记今后可能提供 QoS 1 上行的 MQTT 5 预览会话。在所有已发布的配置中，QoS 1 仍然关闭。在上一版本的 user-management Pod 仍在运行期间，该字段可能缺失；受影响的设备只能以 QoS 0 连接。
- **MQTT 5 预览进程配置。** `dc-mqtt5-frontend` 监听进程通过 `DC_MQTT5_PREVIEW_GENERATION` 和 `DC_MQTT5_LISTENER_PASSWORD` 配置 QoS 1。event-sources 的消息转交功能读取同一个代次值，以及各自用途的密码 `DC_MQTT5_WORKER_PASSWORD` 和 `DC_MQTT5_HANDOFF_APP_PASSWORD`。只要为某个进程设置了其中任意一项，就必须设置该进程所需的全部变量，且代次值必须是不带前导零的正整数，否则该进程会拒绝启动。将这些变量留空，监听进程就只使用 QoS 0，消息转交功能也会保持关闭。
