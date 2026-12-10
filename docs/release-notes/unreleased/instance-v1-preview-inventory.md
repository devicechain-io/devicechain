---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Before setting `spec.recovery`.** Install the updated Instance CRD and use the `dcctl` version from this release. The previous release of `dcctl` refuses to write declarations containing the recovery field, including writes made during bootstrap and upgrade, to preserve the policy.

- **Instance API Preview.** Both Instance API versions accept optional versioned backup and escrow policy references under `spec.recovery`. The provider Preview can show inventory and review an observe-only adoption plan. Each inventory item reports whether its readiness observation matches the current declaration and how old the observation is. The preview exposes no executable actions. Adoption plans resolve an Instance recorded at this release or at v1.14.0. A provider grant names the identity's current incarnation as well as its sign-in name, so it stops applying when the identity is deleted and re-created, disabled, signed out everywhere, or has its password or second factor set or reset. Grant it again after any of these.
- **Prepare for the v2.0 upgrade.** If ingress-nginx serves your instance, follow the [Gateway cutover guide](./ingress-cutover.md) and verify the existing hosts through the Gateway before removing the controller. If a client credentials request sends `resource`, update the client to send an explicit `scope` granting the permissions it uses. For backups, move credentials out of `endpointUrl` into the provider's separate credential settings and use an endpoint URL without userinfo, query or fragment. Test backup and restore with the updated settings before upgrading to v2.0.

## es

- **Antes de configurar `spec.recovery`.** Instala la CRD de Instance actualizada y usa el `dcctl` de esta versión de DeviceChain. Para preservar la política, la versión anterior de `dcctl` rechaza las escrituras de declaraciones que contienen el campo de recuperación, incluidas las que se realizan durante la inicialización y la actualización.

- **Vista previa de la API Instance.** Ambas versiones de la API Instance admiten referencias opcionales y versionadas a políticas de copia de seguridad y custodia en `spec.recovery`. La vista previa del proveedor permite consultar el inventario y revisar un plan de adopción en modo de solo observación. Cada elemento indica si su observación de disponibilidad corresponde a la declaración actual y cuándo se obtuvo. La vista previa no ofrece acciones ejecutables. Los planes de adopción resuelven las instancias registradas en esta versión o en v1.14.0. Un permiso del proveedor indica la encarnación actual de la identidad además de su nombre de inicio de sesión, por lo que deja de aplicarse cuando la identidad se elimina y se vuelve a crear, se deshabilita, se cierran todas sus sesiones o se establece o restablece su contraseña o su segundo factor. Vuelve a concederlo después de cualquiera de estos casos.
- **Preparación para actualizar a v2.0.** Si ingress-nginx sirve tu instancia, sigue la [guía de transición a Gateway](./ingress-cutover.md) y comprueba los nombres de host actuales a través del Gateway antes de retirar el controlador. Si una solicitud de credenciales de cliente envía `resource`, actualiza el cliente para que envíe un `scope` explícito con los permisos que utiliza. Para las copias de seguridad, traslada las credenciales de `endpointUrl` a la configuración de credenciales del proveedor y usa una URL sin información de usuario, consulta ni fragmento. Prueba la copia de seguridad y la restauración con la configuración actualizada antes de pasar a v2.0.

## zh-CN

- **设置 `spec.recovery` 之前。** 请安装更新后的 Instance CRD，并使用随本版本发布的 `dcctl`。为保留恢复策略，上一版本的 `dcctl` 会拒绝写入包含恢复字段的声明，包括引导和升级期间的写入。

- **Instance API 预览。** 两个 Instance API 版本都支持在 `spec.recovery` 中填写可选的带版本备份策略和密钥托管策略引用。提供方 API 预览支持查看实例清单和审核仅观察模式的纳管计划。清单中的每个实例都会显示就绪状态观测是否对应当前声明，以及该观测的时间。预览版不提供可执行操作。纳管计划可解析记录为本版本或 v1.14.0 的实例。提供方授权除登录名外还绑定身份的当前化身，因此当身份被删除后重新创建、被禁用、被全部登出，或其密码或第二因素被设置或重置时，该授权即失效。出现上述任一情况后，请重新授权。
- **为升级到 v2.0 做准备。** 如果实例由 ingress-nginx 提供入口服务，请按 [Gateway 切换指南](./ingress-cutover.md) 操作，并在移除控制器前验证现有主机名可通过 Gateway 访问。如果客户端凭据请求发送 `resource`，请更新客户端，显式发送其所需权限的 `scope`。请将备份凭据从 `endpointUrl` 迁移到提供方的独立凭据设置中，并使用不含用户信息、查询参数或片段的端点 URL。在升级到 v2.0 前，请用更新后的设置验证备份和恢复。
