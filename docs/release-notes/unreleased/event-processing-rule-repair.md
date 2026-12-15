---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Automatic repairs in event processing.** If a repair fails partway through, the live rule engine still picks up saved changes to the device list and threshold values. It retries rule changes and removals that failed to load, without replacing a newer active profile version. When a repair detects a deleted device, it clears that device’s detection state so a replacement using the same token can trigger alarms again.

## es

- **Reparaciones automáticas en el procesamiento de eventos.** Si una reparación falla a mitad de camino, el motor de reglas en ejecución aplica los cambios ya guardados en la lista de dispositivos y los valores de los umbrales. Reintenta cargar los cambios y las eliminaciones de reglas pendientes sin sustituir una versión activa más reciente del perfil. Cuando la reparación detecta que se eliminó un dispositivo, borra su estado de detección para que otro dispositivo con el mismo token pueda volver a activar alarmas.

## zh-CN

- **事件处理中的自动修复。** 即使修复中途失败，运行中的规则引擎仍会应用已保存的设备列表和阈值变更。对于未能加载的规则变更和删除操作，引擎会重试，且不会覆盖已生效的更新版本的设备配置文件。修复过程中发现设备已删除时，系统会清除其检测状态，以便复用同一令牌的新设备可以再次触发告警。
