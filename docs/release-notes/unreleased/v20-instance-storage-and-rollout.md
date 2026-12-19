---
section: before-upgrade
order: 10
---

## en

- **Complete the approved v1.18 rollout and verify Instance storage.** Before moving to v2.0, wait for all services in the instance to finish rolling out the approved v1.18 release. Verify that the Instance CRD uses `v1` for storage and that `status.storedVersions` lists only `v1`. If the CRD still uses `v1beta1` for storage, run `dcctl install` with the v1.18 CLI first. Then run `dcctl instances rewrite-storage --kube-context <context>` to migrate stored objects. If the CRD already uses `v1` but the migration is incomplete, run the rewrite command to finish it. v2.0 also checks for a completed migration or a record that the cluster started with `v1` storage.

## es

- **Completa el despliegue de la versión aprobada de v1.18 y comprueba el almacenamiento de Instance.** Antes de pasar a v2.0, espera a que todos los servicios de la instancia terminen de actualizarse a esa versión de v1.18. Comprueba que la CRD de Instance use `v1` para el almacenamiento y que `status.storedVersions` solo contenga `v1`. Si la CRD aún usa `v1beta1` para el almacenamiento, ejecuta primero `dcctl install` con la CLI de v1.18. Después, ejecuta `dcctl instances rewrite-storage --kube-context <context>` para migrar los objetos guardados. Si la CRD ya usa `v1` pero la migración está pendiente, ejecuta el comando de reescritura para terminarla. v2.0 comprueba además que la migración se haya completado o que conste que el clúster usó `v1` desde el principio.

## zh-CN

- **完成指定的 v1.18 滚动升级，并检查 Instance 存储版本。** 升级到 v2.0 前，请等待实例中的所有服务完成滚动更新，全部运行指定的 v1.18 版本。确认 Instance CRD 使用 `v1` 作为存储版本，且 `status.storedVersions` 中只有 `v1`。如果 CRD 仍使用 `v1beta1` 存储，请先用 v1.18 的命令行工具运行 `dcctl install`，再运行 `dcctl instances rewrite-storage --kube-context <context>` 迁移已存储的对象。如果 CRD 已改用 `v1`，但迁移还未完成，请运行同一条重写命令。v2.0 还会核验迁移完成记录，或核验集群从一开始就使用 `v1` 存储的记录。
