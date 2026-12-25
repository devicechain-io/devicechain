---
section: before-upgrade
---

## en

- **Provider console permissions.** Nobody can change an instance from the console after this upgrade until you grant `management:authorize`, `operations:request` and `operations:approve`. A request to `POST /instances/{id}/operations` now needs `operations:request` instead of `adoption:plan`. If you run a provider with your own database grants instead of `dcctl`, add the new grants from the [fleet chart installation steps](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api) after the migrations and before the new pods start.

## es

- **Permisos de la consola del proveedor.** Tras esta actualización nadie puede cambiar una instancia desde la consola hasta que concedas `management:authorize`, `operations:request` y `operations:approve`. Una solicitud a `POST /instances/{id}/operations` requiere ahora `operations:request` en lugar de `adoption:plan`. Si ejecutas un proveedor con tus propios permisos de base de datos en lugar de `dcctl`, añade los nuevos permisos de los [pasos de instalación del chart de flota](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api) después de las migraciones y antes de que arranquen los pods nuevos.

## zh-CN

- **提供商控制台权限。** 升级后，在您授予 `management:authorize`、`operations:request` 和 `operations:approve` 之前，任何人都无法从控制台更改实例。对 `POST /instances/{id}/operations` 的请求现在需要 `operations:request`，而不是 `adoption:plan`。如果您使用自己的数据库授权而非 `dcctl` 来运行提供方，请在迁移之后、新 Pod 启动之前，按照[车队 Chart 安装步骤](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api)添加新的授权。
