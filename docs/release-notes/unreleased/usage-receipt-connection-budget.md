---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **PostgreSQL connections for usage receipts.** Instances with AI inference or outbound connectors now budget one extra relational database connection per pod for usage receipts, including pods that overlap during a rollout. If the upgrade precheck reports insufficient capacity, increase the cluster's connection budget with `dcctl install --max-connections` before retrying the upgrade.

## es

- **Conexiones de PostgreSQL para comprobantes de uso.** Las instancias con inferencia de IA o conectores de salida ahora reservan una conexión adicional a la base de datos relacional por pod para los comprobantes de uso, incluidos los pods que coinciden durante un despliegue. Si la comprobación previa a la actualización indica que la capacidad es insuficiente, amplíe el presupuesto de conexiones del clúster con `dcctl install --max-connections` antes de reintentar la actualización.

## zh-CN

- **用量回执的 PostgreSQL 连接。** 启用 AI 推理或出站连接器的实例现在为每个 Pod 的用量回执额外预留一个关系数据库连接，其中包括滚动更新期间同时运行的 Pod。如果升级预检报告容量不足，请先通过 `dcctl install --max-connections` 提高集群的连接预算，再重试升级。
