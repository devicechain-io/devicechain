---
section: before-upgrade
---

## en

- **Fleet database grants for collected usage.** This release adds four `provider_usage_*` tables to the Fleet database. `dcctl` applies their grants to a provider it installed. If you manage the database logins yourself, keep this order: run the migrations, apply the new grants, and only then start the new provider API and console. Without the grants the new version does not start. Take them from the [fleet chart instructions](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api). A separate cluster observer with its own login needs the grants in the [provider setup notes](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider).

## es

- **Permisos de la base de datos Fleet para el uso recopilado.** Esta versión añade cuatro tablas `provider_usage_*` a la base de datos Fleet. `dcctl` aplica sus permisos a un proveedor que haya instalado. Si administras tú los usuarios de la base de datos, sigue este orden: ejecuta las migraciones, aplica los permisos nuevos y solo entonces inicia la nueva API y consola del proveedor. Sin los permisos, la versión nueva no arranca. Tómalos de las [instrucciones del chart de flota](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api). Un observador de clústeres independiente con su propio usuario necesita los permisos de las [notas de configuración del proveedor](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider).

## zh-CN

- **为采集的用量授予 Fleet 数据库权限。** 此版本在 Fleet 数据库中新增四张 `provider_usage_*` 表。对于由 `dcctl` 安装的提供方，`dcctl` 会应用相应授权。如果您自行管理数据库登录账户，请按以下顺序操作：先运行迁移，再应用新授权，最后才启动新版提供方 API 和控制台。缺少这些授权时，新版本无法启动。授权见[舰队 chart 说明](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api)。使用独立登录账户的集群观察程序需要[提供方设置说明](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider)中的授权。
