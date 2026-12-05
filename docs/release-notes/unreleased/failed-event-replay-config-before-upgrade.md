---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Remove `infrastructure.messaging.failedEventReplay` from operator-owned configuration Secrets.** Remove the key in any capitalization from both `instance` and `instance-runtime` before upgrading to v1.12. A v1.11 pod that restarts during the rollout rejects the key even when its value is false.

## es

- **Elimina `infrastructure.messaging.failedEventReplay` de los Secrets de configuración que administra el operador.** Antes de actualizar a v1.12, elimina la clave de `instance` e `instance-runtime`, independientemente de cómo se combinen mayúsculas y minúsculas. Un pod de v1.11 que se reinicie durante la actualización gradual rechaza la clave aunque su valor sea false.

## zh-CN

- **从运维人员管理的配置 Secret 中删除 `infrastructure.messaging.failedEventReplay`。** 升级到 v1.12 前，请同时从 `instance` 和 `instance-runtime` 中删除此键，无论其大小写如何。即使值为 false，在滚动升级期间重启的 v1.11 Pod 也会拒绝此键。
