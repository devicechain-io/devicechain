---
section: whats-new
---

## en

- **Tenants across several clusters (Preview).** The fleet provider keeps one list of which instance each tenant lives on. In the provider console you can reserve a tenant's place on an instance, confirm it after the tenant is created with `dcctl tenant create`, and copy the customer's link. Changing the list needs the new `placements:write` project grant, which nobody has by default. Fleet does not move tenants or fail them over. `dcctl fleet-manager provider cluster add` connects a cluster and `cluster remove` disconnects it. The provider console then reads it with an account that can only read. Fleet stops using the token after 90 days, and you renew it with one command. The cluster itself accepts the token until its account is deleted there, which renewing and removing do. See [Tenants across several clusters](./many-clusters.md).

## es

- **Inquilinos en varios clústeres (vista previa).** El proveedor de flota mantiene una sola lista de en qué instancia vive cada inquilino. En la consola del proveedor puedes reservar el lugar de un inquilino en una instancia, confirmarlo cuando lo hayas creado con `dcctl tenant create` y copiar el enlace del cliente. Cambiar la lista requiere el nuevo permiso de proyecto `placements:write`, que nadie tiene por defecto. Fleet no traslada inquilinos ni hace conmutación por error. `dcctl fleet-manager provider cluster add` conecta un clúster y `cluster remove` lo desconecta. La consola del proveedor lo lee entonces con una cuenta de solo lectura. Fleet deja de usar el token a los 90 días y se renueva con un comando. El propio clúster acepta el token hasta que se elimine allí su cuenta, y eso lo hacen la renovación y la retirada. Consulta [Inquilinos en varios clústeres](./many-clusters.md).

## zh-CN

- **多个集群中的租户（预览）。** 舰队提供方用一个列表记录每个租户位于哪个实例。在提供方控制台中，你可以为租户在实例上预留位置，在使用 `dcctl tenant create` 创建租户后确认，并复制客户链接。修改该列表需要新的项目授权 `placements:write`，默认没有任何人拥有它。Fleet 不会迁移租户，也不做故障转移。`dcctl fleet-manager provider cluster add` 接入集群，`cluster remove` 断开集群。提供方控制台随后使用只读账号读取它。Fleet 在 90 天后停止使用令牌，用一条命令即可续订。在该集群上删除对应账号之前，集群本身仍会接受该令牌，续订和移除都会删除该账号。参见[多个集群中的租户](./many-clusters.md)。
