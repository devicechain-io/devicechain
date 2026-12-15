---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Membership and role changes.** Until all user-management pods have upgraded, avoid editing a member and the permissions of their roles at the same time. Operators and tenant administrators now make changes one at a time for the same member. Before saving, the service rechecks the current membership and which roles you may grant. If a concurrent change makes your request invalid, reload the member and review their roles and access scope before retrying.

## es

- **Cambios de miembros y roles.** Hasta que se actualicen todos los pods de user-management, evita editar a la vez los datos de un miembro y los permisos de sus roles. Ahora los cambios de operadores y administradores del inquilino sobre un mismo miembro se aplican de uno en uno. Antes de guardar, el servicio vuelve a comprobar la pertenencia actual al inquilino y qué roles puedes asignar. Si otro cambio simultáneo invalida tu solicitud, vuelve a cargar los datos del miembro y revisa sus roles y su ámbito de acceso antes de reintentar la operación.

## zh-CN

- **成员资格和角色变更。** 在所有 user-management Pod 升级完成前，请避免同时修改某个成员的设置及其角色的权限。现在，系统会依次处理运维人员和租户管理员对同一成员的更改。保存前，服务会重新核对当前成员资格以及你可以授予的角色。如果其他人的并发更改导致请求被拒绝，请重新加载成员信息，检查其角色和访问范围后再重试。
