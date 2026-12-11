---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **PostgreSQL connections for usage receipts.** For AI inference and outbound connectors, `dcctl` now budgets one extra PostgreSQL connection per pod for usage receipts, including rollout surge. If the managed upgrade precheck reports insufficient capacity, increase the cluster's connection budget with `dcctl install --max-connections` before retrying the upgrade. For a chart-only install, check headroom under both the database login limits and the server's `max_connections` before `helm upgrade`. See [upgrading a chart-only install](#chart-only-upgrade) for what to count.

## es

- **Conexiones de PostgreSQL para comprobantes de uso.** Para la inferencia de IA y los conectores de salida, `dcctl` ahora calcula una conexión adicional de PostgreSQL por pod para los comprobantes de uso, incluidos los pods adicionales durante el despliegue. Si la comprobación previa a la actualización gestionada indica que la capacidad es insuficiente, amplía el presupuesto de conexiones del clúster con `dcctl install --max-connections` antes de reintentar la actualización. En una instalación hecha solo con el chart, comprueba el margen con los límites de conexión de los roles de inicio de sesión y con `max_connections` del servidor antes de ejecutar `helm upgrade`. Consulta [actualizar una instalación hecha solo con el chart](#chart-only-upgrade) para saber qué conexiones contar.

## zh-CN

- **用量回执的 PostgreSQL 连接。** 对于 AI 推理和出站连接器，`dcctl` 现在会为每个 Pod 的用量回执额外计入一个 PostgreSQL 连接，包括滚动更新期间临时增加的 Pod。如果托管升级预检报告容量不足，请先通过 `dcctl install --max-connections` 提高集群的连接预算，再重试升级。如果实例仅用 chart 安装，请在运行 `helm upgrade` 前检查数据库登录角色的连接上限和服务器的 `max_connections` 是否都有足够余量。有关应计入的连接，请参阅[升级仅用 chart 安装的实例](#chart-only-upgrade)。
