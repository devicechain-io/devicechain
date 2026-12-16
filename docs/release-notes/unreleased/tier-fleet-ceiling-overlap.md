---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Fleet snapshot tier limits during the rollout.** Wait until all user-management pods run v1.17 before editing the five new tier limits (`fleetTargetsPerOperation`, `fleetUnpostedLines`, `fleetEvidenceOpenLines`, `fleetRetainedLines` and `fleetAttemptsPerSecond`). A v1.16 pod rejects any submitted `config` that contains one of these keys, even if its value is unchanged. If that happens, reload the tier after the rollout and retry. A tier edit saved by a v1.16 pod keeps the latest values of these five limits, including any you cleared, so it cannot overwrite a limit set through v1.17.

## es

- **Límites por nivel de las instantáneas de flota durante el despliegue.** Espere a que todos los pods de user-management ejecuten v1.17 antes de editar los cinco nuevos límites por nivel (`fleetTargetsPerOperation`, `fleetUnpostedLines`, `fleetEvidenceOpenLines`, `fleetRetainedLines` y `fleetAttemptsPerSecond`). Un pod de v1.16 rechaza cualquier `config` enviado que contenga alguna de estas claves, aunque su valor no haya cambiado. Si ocurre, vuelva a cargar el nivel tras el despliegue y reintente. Una edición de nivel guardada por un pod de v1.16 conserva los últimos valores de estos cinco límites, incluidos los que haya eliminado, por lo que no puede sobrescribir un límite establecido mediante v1.17.

## zh-CN

- **升级期间的设备群快照等级限额。** 请等所有 user-management Pod 都运行 v1.17 后，再编辑五项新的等级限额（`fleetTargetsPerOperation`、`fleetUnpostedLines`、`fleetEvidenceOpenLines`、`fleetRetainedLines` 和 `fleetAttemptsPerSecond`）。只要提交的 `config` 包含其中任一键，v1.16 Pod 就会拒绝请求，即使其值没有变化。遇到这种情况，请在升级完成后重新加载该等级并重试。由 v1.16 Pod 保存的等级编辑会保留这五项限额的最新值（包括已清除的限额），因此不会覆盖通过 v1.17 设置的限额。
