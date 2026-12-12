---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **`dcctl install` writes the Instance CRD only as it checked it.** The operator apply now writes the Instance CRD only if it has the same UID and `resourceVersion` as the storage recheck. When the check found no CRD, the apply only creates one. If the CRD was replaced or edited after the check, or one was created in the meantime, the install stops before applying anything else and asks you to rerun it, which checks the CRD again. The install also confirms that it still holds the cluster lease before each object of the operator apply, not only once before it starts.

## es

- **`dcctl install` escribe la CRD de Instance solo tal como la comprobó.** La aplicación del operador ahora escribe la CRD de Instance solo si tiene el mismo UID y `resourceVersion` que en la última comprobación de almacenamiento. Si la comprobación no encontró ninguna CRD, la aplicación solo la crea. Si la CRD se reemplazó o se editó después de la comprobación, o si se creó una entretanto, la instalación se detiene antes de aplicar nada más y le pide que la vuelva a ejecutar, lo que comprueba la CRD de nuevo. La instalación también confirma que sigue manteniendo el arrendamiento del clúster antes de cada objeto de la aplicación del operador, no solo una vez antes de empezar.

## zh-CN

- **`dcctl install` 只按检查时的状态写入 Instance CRD。** 现在，只有当 Instance CRD 的 UID 和 `resourceVersion` 均与存储复查时一致时，Operator 应用才会写入它。如果检查时没有 CRD，应用只会创建一个。如果 CRD 在检查后被替换或编辑，或者在此期间有人创建了 CRD，安装会在应用其他任何内容之前停止，并提示你重新运行安装，重新运行时会再次检查 CRD。安装还会在 Operator 应用的每个对象之前确认自己仍持有集群租约，而不只是在开始前确认一次。
