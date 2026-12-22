---
section: before-upgrade
---

## en

- **Provider console (Preview).** In this release, `dcctl fleet-manager provider upgrade` only reconciles a dcctl-managed provider already running the same stable v2 release as the CLI. Moving to a newer release requires an exact source and target pair qualified in the target release. No forward pairs are qualified in v2.0.0. For reconciliation, have the original plan, escrow, passphrase file and trust files ready. Plan for a pause in sign-in and reuse the same request ID and inputs if you retry. For v1.18 providers installed with Helm, keep using `helm upgrade` with your provider values file.
- **Fleet chart: console Secret names.** When the values include `provider.console`, the chart now also checks that the console's Secrets (`fleet-standing`, `fleet-console-trust`, `fleet-browser` and the previous key, or the names you configure) do not collide with another provider or image-pull Secret. A `helm upgrade` of a v1.18 Helm-installed provider that reuses one of those names fails with `providerIdentity requires dedicated Secret names`. Rename it in your values before upgrading.

## es

- **Consola del proveedor (vista previa).** En esta versión, `dcctl fleet-manager provider upgrade` solo reconcilia un proveedor gestionado con dcctl que ya ejecuta la misma versión estable de v2 que la CLI. Para pasar a una versión más reciente, la versión de destino debe haber validado el par exacto de versiones de origen y destino. En v2.0.0 no se ha validado ningún par de actualización. Para la reconciliación, ten a mano el plan original, el archivo de custodia, el archivo de frase de contraseña y los archivos de confianza. Prevé una pausa del inicio de sesión y usa el mismo identificador de solicitud y los mismos datos de entrada si reintentas. Para proveedores v1.18 instalados con Helm, sigue usando `helm upgrade` con tu archivo de valores.
- **Gráfico de Fleet: nombres de Secret de la consola.** Cuando los valores incluyen `provider.console`, el gráfico comprueba también que los Secret de la consola (`fleet-standing`, `fleet-console-trust`, `fleet-browser` y la clave anterior, o los nombres que configures) no coincidan con otro Secret del proveedor o de extracción de imágenes. Un `helm upgrade` de un proveedor v1.18 instalado con Helm que reutilice uno de esos nombres falla con `providerIdentity requires dedicated Secret names`. Cambia el nombre en tus valores antes de actualizar.

## zh-CN

- **提供方控制台（预览版）。** 在此版本中，`dcctl fleet-manager provider upgrade` 只能协调由 dcctl 管理且已运行与 CLI 完全相同的 v2 稳定版本的提供方。升级到较新版本时，目标版本必须已验证确切的源版本与目标版本组合。v2.0.0 没有通过验证的升级组合。执行协调前，请备好原始计划、密钥托管文件、口令文件和信任文件。登录会暂时中断，重试时请使用相同的请求 ID 和输入。通过 Helm 安装的 v1.18 提供方仍需使用 `helm upgrade` 并传入提供方的值文件。
- **Fleet 图表：控制台 Secret 名称。** 当取值中包含 `provider.console` 时，图表还会检查控制台使用的 Secret（`fleet-standing`、`fleet-console-trust`、`fleet-browser` 和旧密钥，或你配置的名称）是否与其他提供方 Secret 或镜像拉取 Secret 重名。若通过 Helm 安装的 v1.18 提供方复用了这些名称之一，`helm upgrade` 会失败并提示 `providerIdentity requires dedicated Secret names`。请在升级前修改取值中的名称。
