---
section: before-upgrade
order: 65
---

## en

- **Upgrade an enabled Fleet provider with its Helm chart.** `dcctl fleet-manager install` refuses to upgrade a release with `provider.enabled`. Before upgrading the chart, create a new database Secret with both `ca.crt` and a `dsn` using `sslmode=verify-full` and a hostname that matches the server certificate. Set `provider.databaseSecretName` to the new Secret and keep the old one until rollout finishes.

## es

- **Actualiza un proveedor de Fleet habilitado con su chart de Helm.** `dcctl fleet-manager install` rechaza la actualización de una versión con `provider.enabled`. Antes de actualizar el chart, crea un Secret de base de datos nuevo con `ca.crt` y un `dsn` que use `sslmode=verify-full` y un nombre de host que coincida con el certificado del servidor. Configura `provider.databaseSecretName` con el Secret nuevo y conserva el anterior hasta que termine el despliegue.

## zh-CN

- **使用 Helm Chart 升级已启用的 Fleet 提供方。** `dcctl fleet-manager install` 会拒绝升级开启了 `provider.enabled` 的发行实例。升级 Chart 前，创建新的数据库 Secret，包含 `ca.crt` 和 `dsn`。在 `dsn` 中使用 `sslmode=verify-full`，并确保主机名与服务器证书匹配。将 `provider.databaseSecretName` 指向新 Secret，并保留旧 Secret 直到滚动部署完成。
