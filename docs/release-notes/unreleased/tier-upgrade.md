---
section: before-upgrade
---

## en

- **Tenant and tier edits.** Avoid concurrent edits to the same tenant or tier until both the user-management and frontend rollouts finish. Then reload every console tab that was open before the upgrade before making further edits. A v1.16 pod can write a stale row, and an old tab can resend unchanged fields, even when you only rename a tenant.

## es

- **Edición de inquilinos y niveles.** Evite los cambios simultáneos en un mismo inquilino o nivel hasta que terminen los despliegues de user-management y del frontend. Después, antes de volver a editar, recargue todas las pestañas de la consola que estaban abiertas antes de la actualización. Un pod de v1.16 puede escribir una fila desactualizada y una pestaña antigua puede reenviar campos sin cambios, incluso al cambiar solo el nombre de un inquilino.

## zh-CN

- **编辑租户和等级。** 在 user-management 和前端都完成滚动升级之前，请勿并发编辑同一租户或等级。升级完成后，请重新加载升级前已打开的所有控制台标签页，再继续编辑。即使只是重命名租户，v1.16 版 Pod 也可能写回过期的整行数据，旧标签页也可能重新提交未修改的字段。
