---
section: before-upgrade
---

## en

- **Enable or disable devices in bulk (Preview).** `devices.setEnabled` requires the existing fleet permissions for bulk changes, writer enforcement and a verified zero orphan count. No separate feature switch is required. List device tokens explicitly and set `devicesSetEnabled.enabled` to `true` or `false`. Devices already in the requested state are skipped. Each committed change records `SERVER_APPLIED` without waiting for a device report. During a rolling upgrade, use upgraded endpoints to create changes and check progress. A v1.16 endpoint may incorrectly indicate that a device report is required.

## es

- **Habilitar o deshabilitar dispositivos en bloque (Preview).** `devices.setEnabled` requiere los permisos de flota habituales para cambios masivos, la aplicación del protocolo de escritura y la verificación de que no queden registros huérfanos. No hace falta activar la función por separado. Indica una lista explícita de tokens de dispositivos y establece `devicesSetEnabled.enabled` en `true` o `false`. Se omiten los dispositivos que ya están en el estado solicitado. Cada cambio confirmado registra `SERVER_APPLIED` sin esperar un informe del dispositivo. Durante una actualización gradual, usa los puntos de conexión actualizados para crear cambios y consultar el progreso. Un punto de conexión de v1.16 puede indicar por error que se requiere un informe del dispositivo.

## zh-CN

- **批量启用或禁用设备（Preview）。** `devices.setEnabled` 要求具备现有的设备群批量变更权限、强制执行写入协议并确认孤立记录数为零，无需单独开启此功能。请明确列出设备令牌，并将 `devicesSetEnabled.enabled` 设为 `true` 或 `false`。系统会跳过已处于目标状态的设备。每项变更提交后会立即记录 `SERVER_APPLIED`，无需等待设备上报。滚动升级期间，请通过已升级的端点创建变更并查看进度。v1.16 端点可能会误报需要等待设备上报。
