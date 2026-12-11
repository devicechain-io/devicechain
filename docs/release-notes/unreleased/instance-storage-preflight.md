---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Verify a Kubernetes control-plane snapshot before upgrading Instance storage.** Before running `dcctl install` on an existing DeviceChain cluster or running `dcctl upgrade`, have the snapshot owner verify that the current cluster's control plane can be restored from an off-cluster snapshot. In the operator namespace, normally `dc-k8s-system`, create the `dc-instance-storage-snapshot` ConfigMap with `snapshotRef` set to the recovery artifact's identifier, `restoreVerified` set to the string `true`, and `crdUID` set to the UID returned by `kubectl get crd instances.core.devicechain.io -o jsonpath='{.metadata.uid}'` on the target cluster. The installer identity needs cluster-wide `list`, `get`, and `update` access to v1 Instances, read access to the CRD and receipt, and the ability to submit self-subject access reviews. Instance storage remains on v1beta1.

- The installer also needs `get`, `create`, and `update` for `dc-instance-storage-checkpoint` in the operator namespace, and `patch` on `customresourcedefinitions/status` for the `instances.core.devicechain.io` CRD.

## es

- **Verifique una copia de seguridad del plano de control de Kubernetes antes de actualizar el almacenamiento de Instance.** Antes de ejecutar `dcctl install` en un clúster DeviceChain existente o ejecutar `dcctl upgrade`, pida al responsable de la copia que verifique que se puede restaurar el plano de control del clúster actual desde una copia guardada fuera del clúster. En el espacio de nombres del operador, normalmente `dc-k8s-system`, cree el ConfigMap `dc-instance-storage-snapshot` con `snapshotRef` igual al identificador del artefacto de recuperación, `restoreVerified` igual a la cadena `true` y `crdUID` igual al UID que devuelve `kubectl get crd instances.core.devicechain.io -o jsonpath='{.metadata.uid}'` en el clúster de destino. La identidad del instalador necesita permisos `list`, `get` y `update` para Instances v1 en todo el clúster, acceso de lectura a la CRD y al comprobante, y permiso para solicitar revisiones de sus propios permisos. El almacenamiento de Instance sigue usando v1beta1.

- El instalador también necesita los permisos `get`, `create` y `update` para `dc-instance-storage-checkpoint` en el espacio de nombres del operador, y `patch` sobre `customresourcedefinitions/status` para la CRD `instances.core.devicechain.io`.

## zh-CN

- **升级 Instance 存储前，请验证 Kubernetes 控制平面快照。** 在现有 DeviceChain 集群上运行 `dcctl install` 或运行 `dcctl upgrade` 前，请让快照负责人确认可以从集群外保存的快照恢复当前集群的控制平面。在 Operator 命名空间（通常为 `dc-k8s-system`）中创建 ConfigMap `dc-instance-storage-snapshot`，将 `snapshotRef` 设为恢复制品的标识符，将 `restoreVerified` 设为字符串 `true`，并将 `crdUID` 设为在目标集群执行 `kubectl get crd instances.core.devicechain.io -o jsonpath='{.metadata.uid}'` 所返回的 UID。安装程序的身份需要具备整个集群中 v1 Instance 的 `list`、`get` 和 `update` 权限、读取 CRD 和凭据的权限，以及提交自身权限审查的能力。Instance 存储仍使用 v1beta1。

- 安装程序还需要在 Operator 命名空间中对 `dc-instance-storage-checkpoint` 具有 `get`、`create` 和 `update` 权限，并对 `instances.core.devicechain.io` CRD 的 `customresourcedefinitions/status` 具有 `patch` 权限。
