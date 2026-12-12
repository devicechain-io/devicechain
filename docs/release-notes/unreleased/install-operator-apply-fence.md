---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **`dcctl install` writes the Instance CRD only as it checked it.** The operator apply now writes the Instance CRD only if it is still the CRD the install's storage check read, at the same version. When the check found no CRD, the apply goes ahead only if there is still none. If the CRD was replaced or edited after the check, or one was created in the meantime, the install stops before applying anything else and asks you to rerun it, which checks the CRD again. The install also confirms that it still holds the cluster lease before each object of the operator apply, not only once before it starts.

## es

- **`dcctl install` escribe la CRD de Instance solo tal como la comprobó.** La aplicación del operador ahora escribe la CRD de Instance solo si sigue siendo la CRD que leyó la comprobación de almacenamiento de la instalación, en la misma versión. Si la comprobación no encontró ninguna CRD, la aplicación solo continúa si sigue sin haberla. Si la CRD se reemplazó o se editó después de la comprobación, o si se creó una entretanto, la instalación se detiene antes de aplicar nada más y le pide que la vuelva a ejecutar, lo que comprueba la CRD de nuevo. La instalación también confirma que sigue manteniendo el arrendamiento del clúster antes de cada objeto de la aplicación del operador, no solo una vez antes de empezar.

## zh-CN

- **`dcctl install` 只按检查时的状态写入 Instance CRD。** 现在，只有当 Instance CRD 仍是安装的存储检查所读取的那个 CRD 且版本相同时，Operator 应用才会写入它。如果检查时没有 CRD，只有在仍然没有 CRD 时应用才会继续。如果 CRD 在检查后被替换或编辑，或者在此期间有人创建了 CRD，安装会在应用其他任何内容之前停止，并提示你重新运行安装，重新运行时会再次检查 CRD。安装还会在 Operator 应用的每个对象之前确认自己仍持有集群租约，而不只是在开始前确认一次。
