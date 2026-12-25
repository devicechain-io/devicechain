---
section: before-upgrade
---

## en

- **Fleet database grants for collected usage.** This release adds four `provider_usage_*` tables to the Fleet database. `dcctl` applies their grants to a provider it installed. If you manage the database logins yourself, run the migrations and then apply the new grants from the [fleet chart instructions](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api). A separate cluster observer with its own login needs the grants in the [provider setup notes](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider). Until then the provider keeps working without usage.

## es

- **Permisos de la base de datos Fleet para el uso recopilado.** Esta versión añade cuatro tablas `provider_usage_*` a la base de datos Fleet. `dcctl` aplica sus permisos a un proveedor que haya instalado. Si administras tú los usuarios de la base de datos, ejecuta las migraciones y aplica después los permisos nuevos de las [instrucciones del chart de flota](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api). Un observador de clústeres independiente con su propio usuario necesita los permisos de las [notas de configuración del proveedor](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider). Mientras tanto, el proveedor sigue funcionando sin datos de uso.

## zh-CN

- **为采集的用量授予 Fleet 数据库权限。** 此版本在 Fleet 数据库中新增四张 `provider_usage_*` 表。对于由 `dcctl` 安装的提供方，`dcctl` 会应用相应授权。如果您自行管理数据库登录账户，请先运行迁移，再应用[舰队 chart 说明](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api)中的新授权。使用独立登录账户的集群观察程序需要[提供方设置说明](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider)中的授权。在此之前，提供方可继续运行，但没有用量数据。
