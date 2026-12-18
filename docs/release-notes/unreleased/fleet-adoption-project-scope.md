---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Fleet provider adoption (planned for v2.0 Preview).** When you deploy the v2.0 Preview provider, apply the fleet migration and updated provider grants, then provision one adoption key per project. Enable PostgreSQL row-level security once all serving provider pods have the new image and keys. Follow the [fleet chart installation instructions](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api).

## es

- **Adopción mediante el proveedor de flota (prevista para la versión preliminar de v2.0).** Al desplegar el proveedor de la versión preliminar de v2.0, aplica la migración de flota y actualiza los permisos del proveedor. Aprovisiona una clave de adopción por proyecto y habilita la seguridad a nivel de fila en PostgreSQL cuando todos los pods del proveedor que atienden solicitudes tengan la nueva imagen y las claves. Sigue las [instrucciones de instalación del chart de flota](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api).

## zh-CN

- **舰队提供方纳管（计划随 v2.0 预览版提供）。** 部署 v2.0 预览版提供程序时，应用舰队数据库迁移并更新提供程序的数据库权限，然后为每个项目配置一个纳管密钥。等所有正在处理请求的提供程序 Pod 都使用新镜像并获得密钥后，再启用 PostgreSQL 行级安全。请参阅[舰队 Helm Chart 安装说明](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api)。
