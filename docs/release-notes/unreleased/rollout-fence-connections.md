---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Shared PostgreSQL connection budget.** Allow three additional connections per instance when you upgrade with `dcctl`. The rollout fence reserves two for concurrent operator commands and one for the registrar login.

## es

- **Presupuesto de conexiones de PostgreSQL compartido.** Reserva tres conexiones adicionales por instancia al actualizar con `dcctl`. La barrera de despliegue reserva dos para comandos simultáneos del operador y una para el usuario de registro.

## zh-CN

- **共享 PostgreSQL 连接预算。** 使用 `dcctl` 升级时，请为每个实例额外预留三个连接。滚动部署屏障为并发运行的运维命令预留两个连接，并为注册器账号预留一个连接。
