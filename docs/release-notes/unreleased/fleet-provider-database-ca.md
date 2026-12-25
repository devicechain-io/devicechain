---
section: before-upgrade
order: 65
---

## en

- **If you enabled the optional Fleet provider on v1.18.** You installed it with Helm, so upgrade it with [`helm upgrade` and your provider values file](https://docs.devicechain.io/deployment/fleet-manager#rerun). `dcctl fleet-manager install` refuses a release with `provider.enabled`, and `dcctl fleet-manager provider upgrade` only handles a provider that dcctl installed. Do this first:
  - Create a new database Secret with `ca.crt` and a `dsn` that uses `sslmode=verify-full` and a hostname that matches the server certificate. Set `provider.databaseSecretName` to it, and keep the old Secret until the rollout finishes.
  - If your values include `provider.console`, give each of its Secrets a name that no other provider or image-pull Secret uses (by default `fleet-standing`, `fleet-console-trust` and `fleet-browser`). Otherwise the upgrade fails with `providerIdentity requires dedicated Secret names`.
  - Keep adoption keys out of the PostgreSQL logs. For the fleet runtime login, set `log_parameter_max_length` and `log_parameter_max_length_on_error` to `0`, and `debug_print_parse`, `debug_print_rewritten` and `debug_print_plan` to `off`. If `auto_explain` is loaded, set `auto_explain.log_min_duration` to `-1`. Turn off parameter auditing, and keep the provider and dcctl away from proxies that log SQL. These settings apply at the next login, so reconnect the v1.18 pools and check with `SHOW` before you upgrade. If you cannot check, pause adoption. Keep the settings afterwards.

## es

- **Si habilitaste el proveedor de flota opcional en v1.18.** Lo instalaste con Helm, así que actualízalo con [`helm upgrade` y tu archivo de valores del proveedor](https://docs.devicechain.io/es/deployment/fleet-manager#rerun). `dcctl fleet-manager install` rechaza un release con `provider.enabled`, y `dcctl fleet-manager provider upgrade` solo sirve para un proveedor instalado con dcctl. Antes, haz lo siguiente:
  - Crea un Secret de base de datos nuevo con `ca.crt` y un `dsn` que use `sslmode=verify-full` y un nombre de host que coincida con el certificado del servidor. Indícalo en `provider.databaseSecretName` y conserva el Secret anterior hasta que termine el despliegue.
  - Si tus valores incluyen `provider.console`, da a cada uno de sus Secrets un nombre que no use ningún otro Secret del proveedor ni de extracción de imágenes (de forma predeterminada, `fleet-standing`, `fleet-console-trust` y `fleet-browser`). De lo contrario, la actualización falla con `providerIdentity requires dedicated Secret names`.
  - Evita que las claves de adopción lleguen a los registros de PostgreSQL. Para el usuario de ejecución de la flota, configura `log_parameter_max_length` y `log_parameter_max_length_on_error` en `0`, y `debug_print_parse`, `debug_print_rewritten` y `debug_print_plan` en `off`. Si `auto_explain` está cargado, configura `auto_explain.log_min_duration` en `-1`. Desactiva la auditoría de parámetros y evita que el proveedor y dcctl pasen por proxies que registren SQL. Estos ajustes se aplican en el siguiente inicio de sesión, así que reconecta los grupos de conexiones de v1.18 y compruébalos con `SHOW` antes de actualizar. Si no puedes comprobarlos, pausa la adopción. Conserva los ajustes después.

## zh-CN

- **如果你在 v1.18 上启用了可选的舰队提供方。** 它是通过 Helm 安装的，因此请[使用 `helm upgrade` 和提供方的值文件](https://docs.devicechain.io/zh-CN/deployment/fleet-manager#rerun)升级。`dcctl fleet-manager install` 会拒绝启用了 `provider.enabled` 的发行实例，`dcctl fleet-manager provider upgrade` 只处理由 dcctl 安装的提供方。升级前请先完成以下操作：
  - 新建一个数据库 Secret，包含 `ca.crt` 和使用 `sslmode=verify-full` 且主机名与服务器证书匹配的 `dsn`。将 `provider.databaseSecretName` 指向该 Secret，并保留旧 Secret 直到部署完成。
  - 如果值文件包含 `provider.console`，请确保其每个 Secret 的名称不与其他提供方 Secret 或镜像拉取 Secret 重复（默认名称为 `fleet-standing`、`fleet-console-trust` 和 `fleet-browser`）。否则升级会失败并提示 `providerIdentity requires dedicated Secret names`。
  - 防止接管密钥进入 PostgreSQL 日志。为舰队运行时登录账号将 `log_parameter_max_length` 和 `log_parameter_max_length_on_error` 设为 `0`，将 `debug_print_parse`、`debug_print_rewritten` 和 `debug_print_plan` 设为 `off`。如果已加载 `auto_explain`，请将 `auto_explain.log_min_duration` 设为 `-1`。关闭参数审计，并避免提供方和 dcctl 经过会记录 SQL 的代理。这些设置在下次登录时生效，因此请在升级前重新连接 v1.18 的连接池并用 `SHOW` 检查。如果无法检查，请暂停接管。升级后请继续保留这些设置。
