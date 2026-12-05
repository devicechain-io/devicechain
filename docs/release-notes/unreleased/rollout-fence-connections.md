---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Shared PostgreSQL connection budget.** Allow one additional connection per instance when you upgrade with `dcctl`. The rollout fence uses it for trusted inventory operations.

## es

- **Presupuesto de conexiones de PostgreSQL compartido.** Reserva una conexión adicional por instancia al actualizar con `dcctl`. La protección de despliegue la usa para las operaciones de inventario de confianza.

## zh-CN

- **共享 PostgreSQL 连接预算。** 使用 `dcctl` 升级时，请为每个实例预留一个额外的连接。滚动升级保护使用此连接执行可信清单操作。
