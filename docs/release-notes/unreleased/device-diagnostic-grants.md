---
section: before-upgrade
---

## en

- **Device diagnostics Preview.** Keep role changes for diagnostics disabled until all replicas have upgraded. Tenant administrators must explicitly grant `diagnostic:read` and `diagnostic:request` separately, even to members with `*`. Disabling Preview retains existing grants so administrators can remove them.

## es

- **Vista previa del diagnóstico de dispositivos.** Mantén desactivados los cambios de permisos de diagnóstico hasta que se hayan actualizado todas las réplicas. Los administradores del inquilino deben conceder `diagnostic:read` y `diagnostic:request` de forma explícita y por separado, incluso a quienes tengan `*`. Al desactivar la vista previa se conservan los permisos existentes para que los administradores puedan retirarlos.

## zh-CN

- **设备诊断预览。** 所有副本升级完成后才能启用诊断权限配置。租户管理员必须分别显式授予 `diagnostic:read` 和 `diagnostic:request`，即使成员拥有 `*` 也需要单独授权。关闭预览后，系统保留已有授权，管理员仍可将其移除。
