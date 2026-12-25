---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Fleet provider console installation (Preview).** Supply `--console-ca` and `--builtin-ca` to `dcctl fleet-manager provider install`. Use `--dry-run` to preview the Helm phases. A live run verifies adoption isolation and stages the console privately. Complete `provider enroll` and `provider finalize` separately, then repeat install with the original request and escrow. Publication requires private HTTPS verification of every console endpoint. The sign-in address appears after Gateway HTTPS succeeds.
  - For scripts running a live install, exit status `20` with `provider-install-outcome: awaiting-enrollment` on standard output means the private workloads are ready and enrollment and finalization are still pending. Status `0` means live publication completed and was verified. Other install failures exit with status `1`.

## es

- **Instalación de la consola del proveedor de flota (vista previa).** Usa `dcctl fleet-manager provider install` con `--console-ca` y `--builtin-ca`. Añade `--dry-run` para previsualizar las fases de Helm. La instalación verifica el aislamiento de la adopción y despliega la consola en privado. Completa `provider enroll` y `provider finalize` por separado y repite la instalación con la solicitud y el archivo de custodia originales. Se comprueba cada endpoint de la consola por HTTPS en privado antes de publicar. La dirección de acceso aparece tras verificar HTTPS a través del Gateway.
  - En una instalación real desde un script, el código de salida `20` y la línea `provider-install-outcome: awaiting-enrollment` en la salida estándar indican que las cargas privadas están listas y aún faltan la inscripción y la finalización. El código `0` indica que la publicación se completó y se verificó. Los demás fallos de instalación devuelven el código `1`.

## zh-CN

- **舰队提供程序控制台安装（预览）。** 运行 `dcctl fleet-manager provider install` 时提供 `--console-ca` 和 `--builtin-ca`，可用 `--dry-run` 预览 Helm 阶段。安装程序验证接管隔离后在私有网络中部署控制台。分别完成 `provider enroll` 和 `provider finalize`，再使用原请求 ID 和密钥托管文件重复安装。发布前会通过私有 HTTPS 逐一验证控制台端点，确认通过 Gateway 的 HTTPS 访问成功后才显示登录地址。
  - 脚本执行实际安装时，退出状态 `20` 且标准输出为 `provider-install-outcome: awaiting-enrollment`，表示私有工作负载已就绪，仍需注册和最终确认。退出状态 `0` 表示发布已完成并通过验证。其他安装失败返回状态 `1`。
