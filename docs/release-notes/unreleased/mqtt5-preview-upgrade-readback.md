---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **`dcctl upgrade` checks for MQTT 5 Preview state even when the Preview is off.** The v1.15 note says an upgrade that leaves the Preview off is not affected, and that holds for what the upgrade changes. It does not hold for what the upgrade reads first: before it changes anything, `dcctl upgrade` reads the broker configuration, the instance's Secrets, the Helm release history and the running workloads to learn whether the Preview was ever activated. If a required read fails, for example because the account or kubeconfig you run it with cannot read one of them, the upgrade stops with a message that ends "Nothing has been changed". Fix the access, or the unreadable object, and run the upgrade again.

## es

- **`dcctl upgrade` comprueba el estado de la vista previa de MQTT 5 aunque esté desactivada.** La nota de v1.15 dice que una actualización que deja la vista previa desactivada no se ve afectada, y eso es cierto respecto a lo que la actualización modifica. No lo es respecto a lo que lee primero: antes de cambiar nada, `dcctl upgrade` lee la configuración del broker, los Secrets de la instancia, el historial de versiones de Helm y las cargas de trabajo en ejecución para saber si la vista previa llegó a activarse. Si falla una lectura necesaria, por ejemplo porque la cuenta o el kubeconfig con el que lo ejecuta no puede leer alguno de ellos, la actualización se detiene con un mensaje que termina en "Nothing has been changed". Corrija el acceso, o el objeto ilegible, y vuelva a ejecutar la actualización.

## zh-CN

- **即使 MQTT 5 预览处于关闭状态，`dcctl upgrade` 也会检查预览状态。** v1.15 的说明提到，让预览保持关闭的升级不受影响，这对升级所修改的内容成立，但对升级首先读取的内容并不成立：在修改任何内容之前，`dcctl upgrade` 会读取代理配置、实例的 Secret、Helm 发布历史和正在运行的工作负载，以了解预览是否曾被激活。如果必需的读取失败，例如运行该命令所用的账户或 kubeconfig 无法读取其中某一项，升级会停止，并给出以 "Nothing has been changed" 结尾的消息。请修复访问权限或无法读取的对象，然后重新运行升级。
