---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Prepare an existing installation for a future v2.0 upgrade.** Before running the v2.0 `dcctl install` on the cluster, complete the approved v1.18 rollout for every v1.x Instance. The first `dcctl upgrade` to v2.0 checks that the target Instance has completed the approved v1.18 rollout, including Pods still terminating. Both commands require the Instance CRD to store `v1` and report `status.storedVersions: [v1]`, with a completed rewrite record or a valid record that the CRD was created with `v1` storage. If the cluster previously stored `v1beta1`, run `dcctl instances rewrite-storage --kube-context <context>` before upgrading. The checks run during dry runs and repeat under the cluster lock on live runs. `--allow-skipped-minor` cannot bypass them. An upgrade retry with a matching entry record rechecks storage proof and accepts Pods running either the approved v1.18 image or the target image.

## es

- **Prepare una instalación existente para una futura actualización a v2.0.** Antes de ejecutar `dcctl install` de v2.0 en el clúster, complete el despliegue aprobado de v1.18 para cada Instance de v1.x. El primer `dcctl upgrade` a v2.0 comprueba que la Instance de destino haya completado el despliegue aprobado de v1.18, incluidos los pods que aún están terminando. Ambos comandos exigen que la CRD de Instance almacene `v1` e indique `status.storedVersions: [v1]`, con un registro de reescritura completada o un registro válido de que la CRD se creó con almacenamiento `v1`. Si el clúster almacenaba `v1beta1`, ejecute `dcctl instances rewrite-storage --kube-context <context>` antes de actualizar. Las comprobaciones se ejecutan en las simulaciones y se repiten bajo el bloqueo del clúster en las ejecuciones reales. `--allow-skipped-minor` no permite omitirlas. Si se reintenta una actualización con un registro de entrada coincidente, se vuelve a comprobar la evidencia de almacenamiento y se aceptan pods con la imagen aprobada de v1.18 o la imagen de destino.

## zh-CN

- **为现有安装将来升级到 v2.0 做准备。** 在集群上运行 v2.0 的 `dcctl install` 之前，请完成每个 v1.x Instance 的获准 v1.18 滚动部署。首次运行 `dcctl upgrade` 升级到 v2.0 时，会检查目标 Instance 是否已完成获准的 v1.18 滚动部署，包括检查仍在终止的 Pod。两个命令都要求 Instance CRD 使用 `v1` 存储并报告 `status.storedVersions: [v1]`，且具有已完成的改写记录，或证明 CRD 创建时即使用 `v1` 存储的有效记录。如果集群曾使用 `v1beta1` 存储，请在升级前运行 `dcctl instances rewrite-storage --kube-context <context>`。试运行也会执行这些检查，实际运行时会在持有集群锁后再次检查。`--allow-skipped-minor` 无法跳过这些检查。重试升级时，如果进入 v2 的记录与本次升级匹配，命令会重新验证存储证据，并接受运行获准 v1.18 镜像或目标镜像的 Pod。
