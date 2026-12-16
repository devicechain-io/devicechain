---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Bulk device state changes.** Disabling a device queues a request to disconnect its session. A line can show `SERVER_APPLIED` while disconnection is still pending. Re-enabling the device republishes its latest configuration.

## es

- **Activación y desactivación masiva de dispositivos.** Al desactivar un dispositivo, se pone en cola una solicitud para cerrar su sesión. La línea puede indicar `SERVER_APPLIED` aunque la desconexión siga pendiente. Al reactivarlo, se vuelve a publicar su configuración más reciente.

## zh-CN

- **批量启用和停用设备。** 停用设备时，系统会将断开会话的请求加入队列。即使明细已显示 `SERVER_APPLIED`，会话也可能尚未断开。重新启用设备时，系统会再次发布其最新配置。
