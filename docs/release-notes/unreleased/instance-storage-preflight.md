---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **`dcctl install` on an existing cluster and `dcctl upgrade` now check the live Instance CRD and the installer's permissions before changing anything.** They refuse, with the fix in the message, when the CRD is missing, not established, or not serving both `v1` and `v1beta1` with `v1beta1` as its only storage version. They also refuse when the installer identity cannot confirm, through self-subject access reviews, cluster-wide `list`, `get` and `update` on v1 Instances, `get`, `create` and `update` on the `dc-instance-storage-checkpoint` ConfigMap in the operator namespace, and `patch` on `customresourcedefinitions/status` for `instances.core.devicechain.io`. A cluster-admin installer already has all of these. Instance storage stays on `v1beta1`, and nothing is rewritten.
- **Prepare a control-plane snapshot receipt now.** A later release that migrates Instance storage will require one. This release warns when it is missing and carries on. Have the snapshot owner verify that the cluster's control plane can be restored from an off-cluster snapshot, then create the ConfigMap `dc-instance-storage-snapshot` in the operator namespace, normally `dc-k8s-system`. Set `snapshotRef` to the recovery artifact's identifier, `restoreVerified` to the string `true`, and `crdUID` to the output of `kubectl get crd instances.core.devicechain.io -o jsonpath='{.metadata.uid}'`.

## es

- **`dcctl install` sobre un clúster existente y `dcctl upgrade` comprueban ahora la CRD de Instance activa y los permisos del instalador antes de cambiar nada.** Se niegan, con la solución en el mensaje, cuando la CRD falta, no está establecida o no sirve `v1` y `v1beta1` con `v1beta1` como única versión de almacenamiento. También se niegan cuando la identidad del instalador no puede confirmar, mediante revisiones de sus propios permisos, `list`, `get` y `update` en todo el clúster sobre Instances v1; `get`, `create` y `update` sobre el ConfigMap `dc-instance-storage-checkpoint` en el espacio de nombres del operador; y `patch` sobre `customresourcedefinitions/status` de `instances.core.devicechain.io`. Un instalador con cluster-admin ya los tiene todos. El almacenamiento de Instance sigue en `v1beta1` y no se reescribe nada.
- **Prepare ya un comprobante de copia del plano de control.** Una versión posterior que migre el almacenamiento de Instance lo exigirá. Esta versión avisa si falta y continúa. Pida al responsable de la copia que verifique que el plano de control del clúster se puede restaurar desde una copia guardada fuera del clúster y cree después el ConfigMap `dc-instance-storage-snapshot` en el espacio de nombres del operador, normalmente `dc-k8s-system`. Asigne a `snapshotRef` el identificador del artefacto de recuperación, a `restoreVerified` la cadena `true` y a `crdUID` la salida de `kubectl get crd instances.core.devicechain.io -o jsonpath='{.metadata.uid}'`.

## zh-CN

- **在现有集群上运行的 `dcctl install` 以及 `dcctl upgrade` 现在会在做任何更改之前检查当前的 Instance CRD 和安装程序的权限。** 当 CRD 缺失、尚未就绪，或者未同时提供 `v1` 和 `v1beta1`、且 `v1beta1` 不是唯一的存储版本时，它们会拒绝执行，并在消息中给出修复方法。如果安装程序的身份无法通过自身权限审查确认以下权限，它们同样会拒绝：整个集群范围内 v1 Instance 的 `list`、`get` 和 `update`；Operator 命名空间中 ConfigMap `dc-instance-storage-checkpoint` 的 `get`、`create` 和 `update`；以及 `instances.core.devicechain.io` 的 `customresourcedefinitions/status` 的 `patch`。具有 cluster-admin 权限的安装程序已具备上述全部权限。Instance 存储仍为 `v1beta1`，不会改写任何数据。
- **请现在准备控制平面快照凭据。** 之后迁移 Instance 存储的版本将要求提供该凭据；本版本在缺失时只发出警告并继续执行。请让快照负责人确认可以从集群外保存的快照恢复集群的控制平面，然后在 Operator 命名空间（通常为 `dc-k8s-system`）中创建 ConfigMap `dc-instance-storage-snapshot`：将 `snapshotRef` 设为恢复制品的标识符，将 `restoreVerified` 设为字符串 `true`，并将 `crdUID` 设为 `kubectl get crd instances.core.devicechain.io -o jsonpath='{.metadata.uid}'` 的输出。
