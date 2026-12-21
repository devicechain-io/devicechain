---
section: before-upgrade
---

## en

- **Schedule hardware swaps before upgrading.** The upgrade blocks `replaceDevice` before the first service rolls. Replacement remains unavailable in this build because the services cannot yet verify that all work for the outgoing unit has stopped. A refused swap leaves the existing credentials in place.

## es

- **Programe los cambios de equipo antes de actualizar.** La actualización bloquea `replaceDevice` antes de actualizar el primer servicio. Esta versión mantiene el bloqueo porque los servicios aún no pueden verificar que haya cesado toda la actividad pendiente de la unidad anterior. Si se rechaza el cambio, se conservan las credenciales existentes.

## zh-CN

- **请在升级前安排硬件更换。** 升级流程会在更新第一个服务之前禁用 `replaceDevice`。由于各服务还无法确认旧设备的所有待处理任务均已停止，此版本将继续禁用更换操作。更换请求被拒绝时，现有凭据保持不变。
