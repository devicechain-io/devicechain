---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **A v2.0 upgrade will require a converged v1.18 instance and a completed Instance storage rewrite.** `dcctl upgrade` and `dcctl install` from v2.0 refuse, before changing anything and again under the cluster lock, unless every area of the instance runs the approved v1.18 images (pods still terminating count) and `dcctl instances rewrite-storage` has completed on the cluster, so that the Instance CRD stores and reports only `v1`. These checks also run on a dry run and cannot be skipped with `--allow-skipped-minor`. A retry of an upgrade that already passed these checks only confirms that each pod runs the approved v1.18 or the target image, so it can repair a rollout that stalled. Upgrades within 1.x are unchanged. To prepare, finish each v1.18 rollout and run `dcctl instances rewrite-storage --kube-context <context>`.

## es

- **Una actualización a v2.0 exigirá una instancia v1.18 convergida y una reescritura completa del almacenamiento de Instance.** `dcctl upgrade` y `dcctl install` de v2.0 se niegan, antes de cambiar nada y de nuevo bajo el bloqueo del clúster, salvo que todas las áreas de la instancia ejecuten las imágenes aprobadas de v1.18 (cuentan también los pods que aún están terminando) y que `dcctl instances rewrite-storage` se haya completado en el clúster, de modo que la CRD de Instance almacene e informe solo `v1`. Estas comprobaciones también se ejecutan en una simulación y no se pueden omitir con `--allow-skipped-minor`. Un reintento de una actualización que ya superó estas comprobaciones solo confirma que cada pod ejecuta la imagen aprobada de v1.18 o la de destino, de modo que puede reparar un despliegue que se detuvo. Las actualizaciones dentro de 1.x no cambian. Para prepararse, complete cada despliegue de v1.18 y ejecute `dcctl instances rewrite-storage --kube-context <context>`.

## zh-CN

- **升级到 v2.0 将要求实例已完成 v1.18 收敛，并已完成 Instance 存储改写。** 除非实例的每个区域都运行获准的 v1.18 镜像（仍在终止的 Pod 也计入），并且已在集群上完成 `dcctl instances rewrite-storage`，使 Instance CRD 只存储并报告 `v1`，否则 v2.0 的 `dcctl upgrade` 和 `dcctl install` 会在做任何更改之前、以及在持有集群锁后再次拒绝执行。这些检查在试运行中同样执行，且无法通过 `--allow-skipped-minor` 跳过。对已通过这些检查的升级进行重试时，只确认每个 Pod 运行的是获准的 v1.18 镜像或目标镜像，因此可以修复停滞的部署。1.x 之间的升级不受影响。准备工作：完成每次 v1.18 部署，并运行 `dcctl instances rewrite-storage --kube-context <context>`。
