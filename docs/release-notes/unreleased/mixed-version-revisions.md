---
section: before-upgrade
---

## en

- **Tenant and tier revisions are opaque.** Pass back the `revision` GraphQL returned, unchanged. Updated pods now detect an intervening edit made by an older pod even when that edit leaves the database revision counter unchanged, and reject the stale write with `CONFLICT`. Continue to avoid concurrent tenant and tier edits while the rollout runs.

## es

- **Las revisiones de inquilinos y niveles son opacas.** Devuelve sin cambios el `revision` que entregó GraphQL. Los pods actualizados ahora detectan una edición intermedia hecha por un pod anterior aunque esa edición no modifique el contador de revisión de la base de datos, y rechazan la escritura obsoleta con `CONFLICT`. Sigue evitando las ediciones simultáneas de inquilinos y niveles mientras dura la actualización progresiva.

## zh-CN

- **租户和套餐等级的修订值是不透明的。** 请原样回传 GraphQL 返回的 `revision`。即使旧版 Pod 的修改没有改变数据库中的修订计数器，已升级的 Pod 现在也能检测到这次中间修改，并以 `CONFLICT` 拒绝过期的写入。滚动升级期间，请继续避免并发编辑租户和套餐等级。
