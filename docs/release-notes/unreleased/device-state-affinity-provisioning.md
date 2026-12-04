---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Device-state affinity provisioning.** Affinity stays off by default. With affinity enabled, dcctl provisions separate runtime and schema-owner database logins, and Helm runs the owner’s bootstrap Job before starting device-state. Affinity serving and migration of existing instances to affinity are still unavailable. Keep affinity off on serving instances.

## es

- **Aprovisionamiento de afinidad de device-state.** La afinidad sigue desactivada de forma predeterminada. Si se activa, dcctl aprovisiona cuentas de base de datos separadas para el servicio y para el propietario del esquema, y Helm ejecuta el trabajo de inicialización del propietario antes de iniciar device-state. El servicio con afinidad y la migración de instancias existentes a este modo aún no están disponibles. Mantén la afinidad desactivada en las instancias en servicio.

## zh-CN

- **device-state 亲和性预配。** 亲和性默认关闭。启用亲和性后，dcctl 会分别创建运行时和架构所有者的数据库登录角色，Helm 会在启动 device-state 前以架构所有者的身份运行初始化作业。目前尚不支持以亲和性模式提供服务，也不支持将现有实例迁移到此模式。请在提供服务的实例上保持亲和性关闭。
