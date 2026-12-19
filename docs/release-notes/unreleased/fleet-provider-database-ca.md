---
section: before-upgrade
order: 65
---

## en

- **Fleet chart with `provider.enabled`: add the database CA first.** The provider now verifies the PostgreSQL server's certificate. Before you upgrade, add the CA certificate as `ca.crt` to the Secret named in `provider.databaseSecretName`. Without it the new pod does not start, and the previous pod keeps running. Other installations are not affected.

## es

- **Chart de flota con `provider.enabled`: añade antes la CA de la base de datos.** El proveedor verifica ahora el certificado del servidor PostgreSQL. Antes de actualizar, añade el certificado de la CA como `ca.crt` al Secret indicado en `provider.databaseSecretName`. Sin él, el pod nuevo no arranca y el anterior sigue en funcionamiento. Las demás instalaciones no se ven afectadas.

## zh-CN

- **启用了 `provider.enabled` 的设备群 Chart：请先添加数据库 CA 证书。** 提供商服务现在会验证 PostgreSQL 服务器的证书。升级前，请将 CA 证书以 `ca.crt` 为键添加到 `provider.databaseSecretName` 指定的 Secret 中。缺少该证书时，新 Pod 无法启动，旧 Pod 会继续运行。其他安装不受影响。
