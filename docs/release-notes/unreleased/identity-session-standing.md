---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Sign-in standing for the provider (Preview).** The instance administration API adds `identitySessionStanding`, which reports whether an identity token's sign-in can still be used: it has not been signed out or expired, and the identity has not been deleted, disabled or signed out everywhere since. Only the fleet manager's own service token can call it, and only with the exact query the fleet manager is given. That token can call no other administration operation. Every other caller is refused, including a superuser.

## es

- **Vigencia del inicio de sesión para el proveedor (vista previa).** La API de administración de la instancia añade `identitySessionStanding`, que indica si el inicio de sesión de un token de identidad todavía se puede usar: no se ha cerrado ni ha caducado, y desde entonces la identidad no se ha eliminado, deshabilitado ni se han cerrado todas sus sesiones. Solo puede llamarla el propio token de servicio del gestor de flota, y solo con la consulta exacta que se le proporciona. Ese token no puede llamar a ninguna otra operación de administración. Se rechaza a cualquier otro llamante, incluido un superusuario.

## zh-CN

- **提供方的登录状态查询（预览）。** 实例管理 API 新增 `identitySessionStanding`，用于报告某个身份令牌所属的登录是否仍然可用：该登录未被登出或过期，且此后该身份未被删除、禁用或全部登出。只有舰队管理器自身的服务令牌可以调用它，且只能使用为其提供的确切查询。该令牌无法调用任何其他管理操作。其他任何调用方都会被拒绝，包括超级用户。
