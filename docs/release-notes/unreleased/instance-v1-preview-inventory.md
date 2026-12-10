---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Before setting `spec.recovery`.** Install the updated Instance CRD and use the `dcctl` version from this release. The previous release of `dcctl` refuses to write declarations containing the recovery field, including writes made during bootstrap and upgrade, to preserve the policy.

- **Device state and notification policies during the rollout.** A device-state or notification-management replica from v1.14 can report `cached plan must not change result type` once per database connection, on the first read of device state or notification policies that reuses a statement prepared before the migration. Retry the request or send it to an upgraded replica.
- **Prepare for the v2.0 upgrade.** If ingress-nginx serves your instance, follow the [Gateway cutover guide](./ingress-cutover.md) and verify the existing hosts through the Gateway before removing the controller. If a client credentials request sends `resource`, update the client to send an explicit `scope` granting the permissions it uses. For backups, move credentials out of `endpointUrl` into the provider's separate credential settings and use an endpoint URL without userinfo, query or fragment. Test backup and restore with the updated settings before upgrading to v2.0.

## es

- **Antes de configurar `spec.recovery`.** Instala la CRD de Instance actualizada y usa el `dcctl` de esta versión de DeviceChain. Para preservar la política, la versión anterior de `dcctl` rechaza las escrituras de declaraciones que contienen el campo de recuperación, incluidas las que se realizan durante la inicialización y la actualización.

- **Estado de dispositivos y políticas de notificación durante la actualización.** Una réplica de device-state o de notification-management de v1.14 puede informar `cached plan must not change result type` una vez por conexión a la base de datos, en la primera lectura del estado de dispositivos o de las políticas de notificación que reutilice una instrucción preparada antes de la migración. Repite la solicitud o envíala a una réplica ya actualizada.
- **Preparación para actualizar a v2.0.** Si ingress-nginx sirve tu instancia, sigue la [guía de transición a Gateway](./ingress-cutover.md) y comprueba los nombres de host actuales a través del Gateway antes de retirar el controlador. Si una solicitud de credenciales de cliente envía `resource`, actualiza el cliente para que envíe un `scope` explícito con los permisos que utiliza. Para las copias de seguridad, traslada las credenciales de `endpointUrl` a la configuración de credenciales del proveedor y usa una URL sin información de usuario, consulta ni fragmento. Prueba la copia de seguridad y la restauración con la configuración actualizada antes de pasar a v2.0.

## zh-CN

- **设置 `spec.recovery` 之前。** 请安装更新后的 Instance CRD，并使用随本版本发布的 `dcctl`。为保留恢复策略，上一版本的 `dcctl` 会拒绝写入包含恢复字段的声明，包括引导和升级期间的写入。

- **升级期间的设备状态和通知策略。** 在滚动升级期间，v1.14 的 device-state 或 notification-management 副本可能在每个数据库连接上报告一次 `cached plan must not change result type`，发生在首次复用迁移前预编译语句读取设备状态或通知策略时。请重试该请求，或将其发送到已升级的副本。
- **为升级到 v2.0 做准备。** 如果实例由 ingress-nginx 提供入口服务，请按 [Gateway 切换指南](./ingress-cutover.md) 操作，并在移除控制器前验证现有主机名可通过 Gateway 访问。如果客户端凭据请求发送 `resource`，请更新客户端，显式发送其所需权限的 `scope`。请将备份凭据从 `endpointUrl` 迁移到提供方的独立凭据设置中，并使用不含用户信息、查询参数或片段的端点 URL。在升级到 v2.0 前，请用更新后的设置验证备份和恢复。
