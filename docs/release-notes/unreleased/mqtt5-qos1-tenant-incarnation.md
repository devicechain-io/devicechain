---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **User-management's `tenantGovernance` adds an `incarnation` field.** It is the tenant's creation time, so it changes when a tenant token is reused. Device-management reads it to tag MQTT 5 Preview sessions that may later be offered QoS 1 uplinks. QoS 1 stays off in every shipped profile. While user-management pods from the previous release are still running, the field may be missing; affected devices connect with QoS 0 only.

## es

- **`tenantGovernance` de user-management añade el campo `incarnation`.** Es la hora de creación del tenant, así que cambia cuando se reutiliza un token de tenant. Device-management lo lee para marcar las sesiones de la vista previa de MQTT 5 a las que más adelante se podrían ofrecer envíos QoS 1. QoS 1 sigue desactivado en todos los perfiles publicados. Mientras sigan en ejecución pods de user-management de la versión anterior, el campo puede faltar; los dispositivos afectados se conectan solo con QoS 0.

## zh-CN

- **user-management 的 `tenantGovernance` 新增 `incarnation` 字段。** 它是租户的创建时间，因此在租户令牌被重新使用时会改变。device-management 读取它，用于标记今后可能提供 QoS 1 上行的 MQTT 5 预览会话。在所有已发布的配置中，QoS 1 仍然关闭。在上一版本的 user-management Pod 仍在运行期间，该字段可能缺失；受影响的设备只能以 QoS 0 连接。
