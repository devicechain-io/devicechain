---
section: before-upgrade
---

## en

- **Enable or disable devices in bulk.** Use `devices.setEnabled` with an explicit list of device tokens and set `devicesSetEnabled.enabled` to `true` or `false`. Devices already in the requested state are skipped. Each committed change records `SERVER_APPLIED` without waiting for a device report. Writer enforcement and a verified zero orphan count are required. During a rolling upgrade, use upgraded endpoints to create changes and check progress.

## es

- **Habilita o deshabilita dispositivos en bloque.** Usa `devices.setEnabled` con una lista explícita de tokens de dispositivos y establece `devicesSetEnabled.enabled` en `true` o `false`. Se omiten los dispositivos que ya están en el estado solicitado. Cada cambio confirmado registra `SERVER_APPLIED` sin esperar un informe del dispositivo. Es obligatorio aplicar el protocolo de escritura y verificar que no queden registros huérfanos. Durante una actualización gradual, usa los puntos de conexión actualizados para crear cambios y consultar el progreso.

## zh-CN

- **批量启用或禁用设备。** 使用 `devices.setEnabled`，明确列出设备令牌，并将 `devicesSetEnabled.enabled` 设为 `true` 或 `false`。系统会跳过已处于目标状态的设备。每项变更提交后会立即记录 `SERVER_APPLIED`，无需等待设备上报。此操作要求强制执行写入协议，并确认孤立记录数为零。滚动升级期间，请通过已升级的端点创建变更并查看进度。
