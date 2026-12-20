---
section: before-upgrade
order: 65
---

## en

- **Prepare the Fleet provider database Secret before upgrading.** If you have enabled the Fleet provider Preview with `provider.enabled`, create a new Secret with the database CA bundle as `ca.crt` and a `dsn` with `sslmode=verify-full`. Full server verification requires both the CA bundle and a hostname in the DSN that matches the server certificate. Point `provider.databaseSecretName` at the new Secret when you upgrade the chart. Keep the old Secret in place until the rollout finishes.

## es

- **Prepara el Secret de la base de datos del proveedor de flota antes de actualizar.** Si has habilitado la versión preliminar del proveedor de Fleet con `provider.enabled`, crea un Secret nuevo con el paquete de certificados de CA de la base de datos en `ca.crt` y un `dsn` con `sslmode=verify-full`. La verificación completa del servidor requiere el paquete de CA y que el nombre de host del DSN coincida con el certificado del servidor. Configura `provider.databaseSecretName` para usar el nuevo Secret al actualizar el chart. Conserva el Secret anterior hasta que termine el despliegue.

## zh-CN

- **升级前准备设备群提供商的数据库 Secret。** 如果通过 `provider.enabled` 启用了 Fleet 提供方预览，请创建一个新的 Secret，将数据库 CA 证书包存为 `ca.crt`，并在 `dsn` 中设置 `sslmode=verify-full`。完整验证服务器需要 CA 证书包，且 DSN 中的主机名须与服务器证书匹配。升级 Chart 时，将 `provider.databaseSecretName` 指向新的 Secret。请保留原 Secret，直到滚动升级完成。
