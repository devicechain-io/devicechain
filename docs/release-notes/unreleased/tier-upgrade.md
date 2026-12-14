---
section: before-upgrade
---

## en

- **Tier administration.** Avoid concurrent tier edits and tenant reassignments until all v1.16 user-management pods have drained. An old pod can write the entire tier row during a rename and overwrite limits saved by another operator. Reload open console forms after the upgrade.

## es

- **Administración de niveles.** Evite editar niveles o reasignar inquilinos de forma simultánea hasta que se hayan retirado todos los pods de user-management de la versión v1.16. Al cambiar el nombre de un nivel, un pod antiguo puede escribir la fila completa y sobrescribir los límites guardados por otro operador. Vuelva a cargar los formularios abiertos en la consola tras la actualización.

## zh-CN

- **租户等级管理。** 在所有 v1.16 版 user-management Pod 退出之前，请避免并发编辑等级或调整租户所属的等级。重命名等级时，旧版 Pod 可能会写回整行数据，覆盖其他运维人员已保存的限额。升级后，请重新加载控制台中已打开的表单。
