---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **The instance root key has a dedicated Kubernetes Secret.** `dcctl upgrade` copies the existing key into `dci-<id>-root-key` before rolling the workloads. In v1.12, areas that use the key mount both the dedicated Secret and the full `instance` document so v1.11 pods can still restart during the rollout. v1.12 binaries prefer the dedicated Secret. Areas that use shared configuration without the key mount `instance-runtime`. A later release will switch the key-using areas to the key-free document once supported upgrade baselines can read the dedicated Secret. If you manage your Secrets, put the original base64-encoded key in `dci-<id>-root-key` under `rootKey` in namespace `dci-<id>`, and set `instance.existingRootKeySecret=dci-<id>-root-key`. Keep the same key in `instance`. If you also manage `dci-<id>-config`, supply `instance-runtime` as a copy of the instance JSON with `infrastructure.secrets.rootKey` omitted and set `instance.existingSecretChecksum` to that copy's SHA-256.

## es

- **La clave raíz de la instancia tiene un Secret de Kubernetes dedicado.** `dcctl upgrade` copia la clave existente a `dci-<id>-root-key` antes de actualizar las cargas de trabajo. En v1.12, las áreas que usan la clave montan tanto el Secret dedicado como el documento completo `instance` para que los pods de v1.11 puedan reiniciarse durante la actualización gradual. Los binarios de v1.12 dan prioridad al Secret dedicado. Las áreas que usan la configuración compartida sin la clave montan `instance-runtime`. Una versión posterior hará que las áreas que usan la clave monten el documento sin ella cuando todas las versiones de origen admitidas puedan leer el Secret dedicado. Si gestionas tus propios Secrets, guarda la clave original codificada en base64 en la entrada `rootKey` de `dci-<id>-root-key`, en el espacio de nombres `dci-<id>`, y establece `instance.existingRootKeySecret=dci-<id>-root-key`. Conserva la misma clave en `instance`. Si también gestionas `dci-<id>-config`, proporciona en `instance-runtime` una copia del JSON de instancia sin `infrastructure.secrets.rootKey` y establece `instance.existingSecretChecksum` al SHA-256 de esa copia.

## zh-CN

- **实例根密钥现在使用专用 Kubernetes Secret。** `dcctl upgrade` 会在滚动更新工作负载前将现有密钥复制到 `dci-<id>-root-key`。在 v1.12 中，需要该密钥的功能域会同时挂载专用 Secret 和完整的 `instance` 文档，使 v1.11 Pod 能在滚动升级期间重启。v1.12 程序优先使用专用 Secret。使用共享配置且无需根密钥的功能域会挂载 `instance-runtime`。等到所有受支持的升级来源版本均可读取专用 Secret 后，后续版本会将需要根密钥的功能域切换到不含该密钥的配置文档。若自行管理 Secret，请将原有的 base64 编码密钥写入 `dci-<id>` 命名空间中 `dci-<id>-root-key` 的 `rootKey` 条目，并设置 `instance.existingRootKeySecret=dci-<id>-root-key`。请在 `instance` 中保留同一密钥。若也自行管理 `dci-<id>-config`，请在 `instance-runtime` 中提供去掉 `infrastructure.secrets.rootKey` 的实例 JSON 副本，并将 `instance.existingSecretChecksum` 设为该副本的 SHA-256 摘要。
