---
section: before-upgrade
---

## en

- **Static group membership in bulk (Preview).** Leave this feature off until every device-management pod has been upgraded and all older pods have stopped. Older pods can delete groups without taking the membership lock. Then set `DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED=true` on device-management and check `bulkChangeReadiness` on each pod. Use `groups.membership` with explicit device tokens, `groupsMembership.groupToken` naming a static device group that is not an access scope, and an `action` of `ADD` or `REMOVE`. Unchanged devices are skipped. Committed changes record `SERVER_APPLIED` without waiting for a device report.

## es

- **Cambios en bloque de pertenencia a grupos estáticos (versión preliminar).** Mantén la función desactivada hasta actualizar todos los pods de device-management y detener los antiguos. Los pods antiguos pueden eliminar grupos sin adquirir el bloqueo de pertenencia. Después, configura `DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED=true` en device-management y comprueba `bulkChangeReadiness` en cada pod. Usa `groups.membership` con una lista explícita de tokens de dispositivos, `groupsMembership.groupToken` con el token de un grupo estático de dispositivos que no sea un ámbito de acceso, y la acción `action` con valor `ADD` o `REMOVE`. Se omiten los dispositivos que ya están en el estado solicitado. Cada cambio confirmado registra `SERVER_APPLIED` sin esperar un informe del dispositivo.

## zh-CN

- **批量更改静态组成员（预览版）。** 在所有 device-management Pod 升级完成且旧版 Pod 全部停止之前，请保持此功能关闭。旧版 Pod 删除组时可能不会获取成员关系锁。随后，在 device-management 上设置 `DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED=true`，并检查每个 Pod 的 `bulkChangeReadiness`。使用 `groups.membership` 时，请明确列出设备令牌，指定 `groupsMembership.groupToken`（须为静态设备组，且不能是访问范围），并将 `action` 设为 `ADD` 或 `REMOVE`。系统会跳过已处于目标状态的设备。每项变更提交后会立即记录 `SERVER_APPLIED`，无需等待设备上报。
