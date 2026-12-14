---
section: before-upgrade
---

## en

- **Tenant and tier edits.** Avoid concurrent edits to the same tenant or tier until both user-management and frontend rollouts finish and all operators reload their open console tabs. This includes renaming a tenant while someone else reassigns it. A v1.16 pod can write a stale row, and an old console can resend unchanged fields. The updated console saves only changed fields and refreshes the form after saving. When two edits change the same field, the last write wins. Each `config` object counts as one field.

## es

- **Edición de inquilinos y niveles.** Evite los cambios simultáneos en un mismo inquilino o nivel hasta que terminen los despliegues de user-management y del frontend y cada operador vuelva a cargar las pestañas abiertas de la consola. Esto incluye cambiar el nombre de un inquilino mientras otra persona lo reasigna a otro nivel. Un pod de v1.16 puede escribir una fila desactualizada y una consola antigua puede reenviar campos sin cambios. La consola actualizada solo guarda los campos modificados y actualiza el formulario al guardar. Si se modifica el mismo campo dos veces, prevalece la última escritura. Cada objeto `config` cuenta como un solo campo.

## zh-CN

- **编辑租户和等级。** 请等到 user-management 和前端都完成滚动升级，且所有操作人员都重新加载了已打开的控制台标签页后，再并发编辑同一租户或等级。升级期间，请勿在他人调整租户所属等级时重命名该租户。v1.16 版 Pod 可能写回过期的整行数据，旧版控制台也可能重新提交未修改的字段。新版控制台仅提交有改动的字段，保存后会刷新表单。如果多人修改同一字段，最后一次写入生效，整个 `config` 对象也按一个字段处理。
