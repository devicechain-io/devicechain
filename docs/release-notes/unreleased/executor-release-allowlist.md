---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Executor (Preview): approved releases and executor protocol 2.** The in-cluster executor now refuses a Bootstrap or Upgrade request as `ReleaseNotAllowed` unless the request names its release in the new `spec.release` field and that release is approved on the enrollment. `dcctl executor releases allow` approves the release of the `dcctl` you run it with. It records the digests of the release's chart and images under the new `spec.approvedReleases` field of `ExecutorEnrollment/cluster`. An approval cannot be edited or removed. A released `dcctl` now reports the digest of its release's artifact list on a new `manifest:` line of `dcctl version`. This release's `dcctl executor enroll` declares executor protocol 2, so enroll this release's executor image with it: an executor image from an earlier release reports the enrollment `ProtocolUnsupported` and decides no requests. An enrollment's protocol never goes down, and an approval needs protocol 2, so the cluster refuses a previous release's `dcctl executor enroll`; that command may already have pointed the executor at its own image, and running this release's `dcctl executor enroll` again puts it back. The executor still executes no operations in this Preview.

## es

- **Ejecutor (Preview): versiones aprobadas y protocolo de ejecutor 2.** El ejecutor en el clúster ahora rechaza una solicitud Bootstrap o Upgrade como `ReleaseNotAllowed` salvo que la solicitud nombre su versión en el nuevo campo `spec.release` y esa versión esté aprobada en el registro. `dcctl executor releases allow` aprueba la versión del `dcctl` con el que lo ejecutas. Registra los digests del chart y de las imágenes de la versión en el nuevo campo `spec.approvedReleases` de `ExecutorEnrollment/cluster`. Una aprobación no se puede editar ni eliminar. Un `dcctl` publicado ahora muestra el digest de la lista de artefactos de su versión en una nueva línea `manifest:` de `dcctl version`. El `dcctl executor enroll` de esta versión declara el protocolo de ejecutor 2, así que registra con él la imagen de ejecutor de esta versión: una imagen de ejecutor de una versión anterior marca el registro como `ProtocolUnsupported` y no decide ninguna solicitud. El protocolo de un registro nunca baja, y una aprobación requiere el protocolo 2, así que el clúster rechaza el `dcctl executor enroll` de una versión anterior; ese comando puede haber apuntado ya el ejecutor a su propia imagen, y volver a ejecutar el `dcctl executor enroll` de esta versión lo restaura. El ejecutor sigue sin ejecutar ninguna operación en esta Preview.

## zh-CN

- **执行器（Preview）：已批准的版本与执行器协议 2。** 集群内执行器现在会以 `ReleaseNotAllowed` 拒绝 Bootstrap 或 Upgrade 请求，除非请求在新的 `spec.release` 字段中指明其版本，且该版本已在注册上获批。`dcctl executor releases allow` 批准你所运行的 `dcctl` 自身的版本，并把该版本 chart 与镜像的摘要记录在 `ExecutorEnrollment/cluster` 新的 `spec.approvedReleases` 字段下。批准不可编辑或删除。正式发布的 `dcctl` 现在会在 `dcctl version` 新增的 `manifest:` 行显示其版本制品列表的摘要。本版本的 `dcctl executor enroll` 声明执行器协议 2，因此请用它注册本版本的执行器镜像：较早版本的执行器镜像会把该注册报告为 `ProtocolUnsupported`，且不对任何请求作出裁决。注册的协议版本只升不降，且批准要求协议 2，因此集群会拒绝上一版本的 `dcctl executor enroll`；该命令可能已经把执行器指向了自己的镜像，再次运行本版本的 `dcctl executor enroll` 即可恢复。在本 Preview 中，执行器仍不执行任何操作。
