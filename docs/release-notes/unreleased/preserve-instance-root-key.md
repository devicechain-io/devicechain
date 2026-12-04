---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Keep the deployed instance root key.** Helm checks the dedicated Secret and legacy configuration before changing a live release. If Helm still manages the instance config, keep the original inline value when switching to an external root-key Secret so older pods can restart during the rollout. Keep self-managed `instance-runtime` documents free of `infrastructure.secrets.rootKey` and remove references to the dedicated key or legacy `instance` from `extraEnv` in areas that do not use the root key. Escrow verification refuses to certify recovery when the deployed copies disagree.

## es

- **Conserva la clave raíz desplegada de la instancia.** Helm comprueba el Secret dedicado y la configuración anterior antes de modificar una instalación activa. Si Helm aún administra la configuración de la instancia, conserva el valor original en línea al pasar a un Secret externo para que los pods antiguos puedan reiniciarse durante la actualización. Omite `infrastructure.secrets.rootKey` en los documentos `instance-runtime` administrados por tu cuenta y elimina de `extraEnv` las referencias a la clave dedicada o a la entrada anterior `instance` en las áreas que no usan la clave raíz. La verificación de custodia rechaza certificar la recuperación si las copias desplegadas difieren.

## zh-CN

- **保留实例已部署的根密钥。** Helm 在修改运行中的版本之前会检查专用 Secret 和旧版配置。如果实例配置仍由 Helm 管理，切换到外部根密钥 Secret 时请保留原有的内联值，以便旧版 Pod 在滚动升级期间能够重启。请从自行管理的 `instance-runtime` 文档中移除 `infrastructure.secrets.rootKey`，并从无需根密钥的功能区的 `extraEnv` 中移除对专用密钥或旧版 `instance` 条目的引用。如果已部署的两份密钥不一致，托管验证将拒绝确认可恢复性。
