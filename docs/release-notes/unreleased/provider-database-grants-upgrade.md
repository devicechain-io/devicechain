---
section: before-upgrade
---

## en

- **Provider database grants.** If you run a provider with your own database grants instead of `dcctl`, add the new grants from the [fleet chart installation steps](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api) after the migrations and before the new pods start. A provider login that does not own the tables also needs the adoption key of each project it manages.

## es

- **Permisos de base de datos del proveedor.** Si ejecutas un proveedor con tus propios permisos de base de datos en lugar de `dcctl`, añade los nuevos permisos de los [pasos de instalación del chart de flota](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api) después de las migraciones y antes de que arranquen los pods nuevos. Un usuario de base de datos del proveedor que no es propietario de las tablas necesita también la clave de adopción de cada proyecto que gestiona.

## zh-CN

- **提供商数据库授权。** 如果您使用自己的数据库授权而非 `dcctl` 来运行提供商，请在迁移之后、新 Pod 启动之前，按照[车队 Chart 安装步骤](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api)添加新的授权。如果提供商的数据库登录不是表的所有者，还需要其所管理的每个项目的纳管密钥。
