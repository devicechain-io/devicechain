---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Fleet snapshot tier limits during the rollout.** Wait until both the user-management and frontend rollouts finish before editing the five new tier limits (`fleetTargetsPerOperation`, `fleetUnpostedLines`, `fleetEvidenceOpenLines`, `fleetRetainedLines` and `fleetAttemptsPerSecond`), then reload any console tab opened before or during the upgrade. A v1.16 pod rejects any submitted `config` that contains one of these keys, even if its value is unchanged; if that happens, reload the tier after the rollout and retry. An edit to an existing tier saved by a v1.16 pod keeps the latest values of these five limits, including any you cleared. A console tab opened before the upgrade can still submit its old settings to a v1.17 pod, which replaces them as a whole, and a v1.16 save racing a tier deletion can recreate the deleted tier with its old limits. Do not delete tiers until the rollout finishes.

## es

- **Límites por nivel de las instantáneas de flota durante el despliegue.** Espere a que terminen los despliegues de user-management y del frontend antes de editar los cinco nuevos límites por nivel (`fleetTargetsPerOperation`, `fleetUnpostedLines`, `fleetEvidenceOpenLines`, `fleetRetainedLines` y `fleetAttemptsPerSecond`) y, después, vuelva a cargar las pestañas de la consola abiertas antes o durante la actualización. Un pod de v1.16 rechaza cualquier `config` enviado que contenga alguna de estas claves, aunque su valor no haya cambiado; si ocurre, vuelva a cargar el nivel tras el despliegue y reintente. Una edición de un nivel existente guardada por un pod de v1.16 conserva los últimos valores de estos cinco límites, incluidos los que haya eliminado. Una pestaña de la consola abierta antes de la actualización aún puede enviar su configuración antigua a un pod de v1.17, que la sustituye por completo, y un guardado de v1.16 simultáneo con la eliminación de un nivel puede volver a crear ese nivel con sus límites antiguos. No elimine niveles hasta que termine el despliegue.

## zh-CN

- **升级期间的设备群快照等级限额。** 请等 user-management 和前端都完成升级后，再编辑五项新的等级限额（`fleetTargetsPerOperation`、`fleetUnpostedLines`、`fleetEvidenceOpenLines`、`fleetRetainedLines` 和 `fleetAttemptsPerSecond`），并重新加载升级前或升级期间打开的控制台标签页。只要提交的 `config` 包含其中任一键，v1.16 Pod 就会拒绝请求，即使其值没有变化；遇到这种情况，请在升级完成后重新加载该等级并重试。由 v1.16 Pod 保存的现有等级编辑会保留这五项限额的最新值（包括已清除的限额）。但升级前打开的控制台标签页仍可能把旧设置提交给 v1.17 Pod，并整体替换现有设置；与删除等级同时发生的 v1.16 保存也可能以旧限额重新创建已删除的等级。升级完成前请勿删除等级。
