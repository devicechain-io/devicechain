---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **PostgreSQL settings.** Before upgrading, remove database and role defaults for `devicechain.control_write` and `devicechain.attr_purge_tenant`. Check server settings and connection startup options too. Inheriting a nonempty value for either marker can stop the control guard migration.

## es

- **Configuración de PostgreSQL.** Antes de actualizar, elimina los valores predeterminados de `devicechain.control_write` y `devicechain.attr_purge_tenant` en la base de datos y en los roles. Revisa también la configuración del servidor y las opciones de inicio de las conexiones. Si la sesión hereda un valor no vacío para cualquiera de estos marcadores, la migración de los controles de escritura puede fallar.

## zh-CN

- **PostgreSQL 设置。** 升级前，请清除数据库和角色为 `devicechain.control_write` 和 `devicechain.attr_purge_tenant` 设置的默认值，并检查服务器配置和连接启动参数。如果会话继承了任一标记的非空值，写入保护机制的迁移可能会失败。
