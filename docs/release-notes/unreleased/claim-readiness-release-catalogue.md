---
section: whats-new
---

## en

- **Writer census release catalogue.** A release build of `dcctl` now writes the release's functional-area image catalogue (each area image's index digest and its per-platform image digests, bound to the release and its manifest digest) into the new `claimReadinessCensus.release` chart value. When `claimReadinessCensus.enabled` is on, the chart stores it in an immutable ConfigMap named after its content and mounts it read-only into user-management's census volume only, so a new catalogue rolls user-management. The value is written by `dcctl` and cannot be set through `--values`. Builds without a stamped release record, explicit `--build`, registry or tag selections, and upgrades that keep an older release's pins write no catalogue. The census role and its permissions are unchanged, and claims remain in SHADOW.

## es

- **Catálogo de versión para el censo de escritores.** Una compilación de versión de `dcctl` ahora escribe el catálogo de imágenes de las áreas funcionales de la versión (el digest del índice de cada imagen de área y los digests de sus imágenes por plataforma, vinculados a la versión y al digest de su manifiesto) en el nuevo valor del chart `claimReadinessCensus.release`. Cuando `claimReadinessCensus.enabled` está activado, el chart lo guarda en un ConfigMap inmutable cuyo nombre deriva de su contenido y lo monta, solo en lectura, únicamente en el volumen del censo de user-management, por lo que un catálogo nuevo reinicia user-management de forma escalonada. `dcctl` escribe el valor y no se puede fijar con `--values`. Las compilaciones sin un registro de versión sellado, las selecciones explícitas de `--build`, registro o etiqueta y las actualizaciones que conservan las fijaciones de una versión anterior no escriben catálogo. El rol del censo y sus permisos no cambian, y las reclamaciones siguen en SHADOW.

## zh-CN

- **写入方普查的版本目录。** `dcctl` 的发布构建现在会把该版本的功能区域镜像目录（每个区域镜像的索引摘要及其各平台镜像摘要，并绑定到该版本及其清单摘要）写入新的 Chart 值 `claimReadinessCensus.release`。启用 `claimReadinessCensus.enabled` 时，Chart 将其保存在一个按内容命名的不可变 ConfigMap 中，并且只以只读方式挂载到 user-management 的普查卷，因此新的目录会滚动更新 user-management。该值由 `dcctl` 写入，不能通过 `--values` 设置。没有盖章发布记录的构建、显式指定 `--build`、镜像仓库或标签的情况，以及保留旧版本镜像固定的升级，都不会写入目录。普查角色及其权限保持不变，声明仍处于 SHADOW 模式。
