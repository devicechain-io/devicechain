---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Dashboard share links.** Before enabling share links for any tenant, configure the device-management client in dashboard-management. Dashboard-management refuses to start if it cannot set up that client. To create links, an unscoped tenant administrator must have an explicit `dashboard:share-link` grant in addition to `member:write` and `dashboard:write`. A wildcard-only grant cannot create links. Deleted tenants cannot create new links.

## es

- **Enlaces para compartir paneles.** Antes de habilitar estos enlaces para cualquier tenant, configure el cliente de device-management en dashboard-management. Dashboard-management no se iniciará si no puede configurar ese cliente. Para crear enlaces, un administrador del tenant sin restricciones de ámbito debe tener el permiso explícito `dashboard:share-link` además de `member:write` y `dashboard:write`. Un permiso que solo contiene el comodín no permite crear enlaces. Los tenants eliminados no pueden crear enlaces nuevos.

## zh-CN

- **仪表板共享链接。** 为任何租户启用共享链接之前，请在 dashboard-management 中配置 device-management 客户端。如果无法初始化该客户端，dashboard-management 将拒绝启动。创建链接需要租户管理员不受范围限制，并且除 `member:write` 和 `dashboard:write` 之外，还拥有明确授予的 `dashboard:share-link` 权限。仅拥有通配符权限无法创建链接。已删除的租户无法创建新链接。
