---
section: before-upgrade
---

## en

- **Tenant and tier edits.** Avoid concurrent edits to the same tenant or tier until both the user-management and frontend rollouts finish. Then reload every console tab that was open before or during the upgrade, and reopen any tenant or tier you are editing. A v1.16 pod can write a stale row, and a record loaded from an older pod lacks the revision needed to detect a conflicting save, so an old tab can resend unchanged fields, even when you only rename a tenant.

## es

- **Edición de inquilinos y niveles.** Evite los cambios simultáneos en un mismo inquilino o nivel hasta que terminen los despliegues de user-management y del frontend. Después, recargue todas las pestañas de la consola que estaban abiertas antes o durante la actualización y vuelva a abrir el inquilino o el nivel que esté editando. Un pod de v1.16 puede escribir una fila desactualizada, y un registro cargado desde un pod anterior carece de la revisión necesaria para detectar un guardado en conflicto, por lo que una pestaña antigua puede reenviar campos sin cambios, incluso al cambiar solo el nombre de un inquilino.

## zh-CN

- **编辑租户和等级。** 在 user-management 和前端都完成滚动升级之前，请勿并发编辑同一租户或等级。升级完成后，请重新加载升级前或升级期间已打开的所有控制台标签页，并重新打开正在编辑的租户或等级。即使只是重命名租户，v1.16 版 Pod 也可能写回过期的整行数据；从旧版 Pod 加载的记录缺少用于检测冲突保存的修订号，旧标签页也可能重新提交未修改的字段。
