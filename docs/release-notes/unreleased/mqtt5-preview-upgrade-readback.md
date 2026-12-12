---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **`dcctl upgrade` checks for MQTT 5 Preview state even when the Preview is off.** Before applying changes, it checks the Preview login Secrets, broker configuration and Helm release history. It checks Jobs, Deployments and Pods when neither Helm nor the broker shows activation. If a required read fails, the upgrade stops with a message ending in "Nothing has been changed". Restore access or repair the named object, then retry.

## es

- **`dcctl upgrade` comprueba el estado de la vista previa de MQTT 5 aunque esté desactivada.** Antes de aplicar cambios, comprueba los Secrets de acceso de la vista previa, la configuración del broker y el historial de revisiones del release de Helm. Comprueba los Jobs, Deployments y Pods cuando ni Helm ni el broker muestran que se haya activado. Si falla una lectura necesaria, la actualización se detiene con un mensaje que termina en "Nothing has been changed". Restablece el acceso o corrige el objeto indicado y vuelve a intentarlo.

## zh-CN

- **即使 MQTT 5 预览处于关闭状态，`dcctl upgrade` 也会检查预览状态。** 在应用变更之前，它会检查预览登录凭据的 Secret、代理配置和 Helm 发布历史。如果 Helm 和代理都没有显示预览曾激活，它还会检查 Job、Deployment 和 Pod。如果必需的读取失败，升级会停止，并给出以 "Nothing has been changed" 结尾的消息。请恢复访问权限或修复提示中指明的对象，然后重试。
