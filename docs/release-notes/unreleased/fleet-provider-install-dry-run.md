---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Fleet provider console installation (Preview).** Supply `--console-ca` and `--builtin-ca` to `dcctl fleet-manager provider install`. Use `--dry-run` to preview the Helm phases. A live run verifies adoption isolation and stages the console privately. Complete `provider enroll` and `provider finalize` separately, then repeat install with the original request and escrow. Publication requires private HTTPS verification of every console endpoint. The sign-in address appears after Gateway HTTPS succeeds.

## es

- **Instalación de la consola del proveedor de flota (vista previa).** Usa `dcctl fleet-manager provider install` con `--console-ca` y `--builtin-ca`. Añade `--dry-run` para previsualizar las fases de Helm. La instalación verifica el aislamiento de la adopción y despliega la consola en privado. Completa `provider enroll` y `provider finalize` por separado y repite la instalación con la solicitud y el archivo de custodia originales. Se comprueba cada endpoint de la consola por HTTPS en privado antes de publicar. La dirección de acceso aparece tras verificar HTTPS a través del Gateway.

## zh-CN

- **舰队提供程序控制台安装（预览）。** 运行 `dcctl fleet-manager provider install` 时提供 `--console-ca` 和 `--builtin-ca`，可用 `--dry-run` 预览 Helm 阶段。安装程序验证接管隔离后在私有网络中部署控制台。分别完成 `provider enroll` 和 `provider finalize`，再使用原请求 ID 和密钥托管文件重复安装。发布前会通过私有 HTTPS 逐一验证控制台端点，确认通过 Gateway 的 HTTPS 访问成功后才显示登录地址。
