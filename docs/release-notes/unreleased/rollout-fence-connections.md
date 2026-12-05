---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Shared PostgreSQL connection budget.** Allow two additional connections per instance when you upgrade with `dcctl`. The rollout fence uses one connection each for database ownership and trusted inventory operations.

## es

- **Presupuesto de conexiones de PostgreSQL compartido.** Reserva dos conexiones adicionales por instancia al actualizar con `dcctl`. La protección de despliegue usa una conexión para el propietario de los objetos de base de datos y otra para las operaciones de inventario de confianza.

## zh-CN

- **共享 PostgreSQL 连接预算。** 使用 `dcctl` 升级时，请为每个实例预留两个额外的连接。滚动升级保护分别为数据库对象所有者和可信清单操作使用一个连接。
