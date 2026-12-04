---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **The instance root key has a dedicated Kubernetes Secret.** `dcctl upgrade` copies the existing key into `dci-<id>-root-key` before rolling the workloads. Only areas that open the secret store or derive credential keys mount it. If you manage your Secrets, create this Secret in `dci-<id>` with the original base64-encoded key under `rootKey`, and set `instance.existingRootKeySecret=dci-<id>-root-key`. If you also supply the config Secret, add `instance-runtime` to `dci-<id>-config` with a copy of the instance JSON that omits `infrastructure.secrets.rootKey`. Set `instance.existingSecretChecksum` to that copy's SHA-256. Preserve the legacy key in `instance` during the v1.12 rollout for older pods. A later release will retire the legacy field.

## es

- **La clave raíz de la instancia tiene un Secret de Kubernetes dedicado.** `dcctl upgrade` copia la clave existente a `dci-<id>-root-key` antes de actualizar las cargas de trabajo. Solo lo montan las áreas que abren el almacén de secretos o derivan claves para credenciales. Si gestionas tus propios Secrets, crea este Secret en `dci-<id>` con la clave original codificada en base64 en la entrada `rootKey` y establece `instance.existingRootKeySecret=dci-<id>-root-key`. Si también proporcionas el Secret de configuración, añade `instance-runtime` a `dci-<id>-config` con una copia del JSON de instancia sin `infrastructure.secrets.rootKey`. Establece `instance.existingSecretChecksum` al SHA-256 de esa copia. Durante la actualización gradual a v1.12, conserva la clave anterior en `instance` para los pods antiguos. Una versión posterior retirará el campo anterior.

## zh-CN

- **实例根密钥现在使用专用 Kubernetes Secret。** `dcctl upgrade` 会在滚动更新工作负载前将现有密钥复制到 `dci-<id>-root-key`。只有打开机密存储或派生凭据密钥的功能域才会挂载它。若自行管理 Secret，请在 `dci-<id>` 命名空间中创建该 Secret，将原有的 base64 编码密钥写入 `rootKey`，并设置 `instance.existingRootKeySecret=dci-<id>-root-key`。若也自行提供配置 Secret，请在 `dci-<id>-config` 中添加 `instance-runtime`，写入去掉 `infrastructure.secrets.rootKey` 的实例 JSON 副本，并将 `instance.existingSecretChecksum` 设为该副本的 SHA-256 摘要。滚动升级至 v1.12 时，请保留 `instance` 中的旧密钥供旧 Pod 使用。后续版本将移除旧字段。
