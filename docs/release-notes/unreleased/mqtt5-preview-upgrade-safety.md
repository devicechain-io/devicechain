---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **MQTT 5 Preview credentials.** If every Preview login Secret is missing, `dcctl upgrade` stops before changing the broker. If only some Preview login Secrets are missing, run the upgrade without `--skip-infrastructure` so it can install replacement credentials on the broker. Restore the matching credentials before retrying if an existing Secret disagrees with the broker.

## es

- **Credenciales de la versión preliminar de MQTT 5.** Si faltan todos los Secrets de acceso de la versión preliminar, `dcctl upgrade` se detiene antes de modificar el bróker. Si solo faltan algunos, ejecuta la actualización sin `--skip-infrastructure` para que pueda instalar las credenciales de reemplazo en el bróker. Si un Secret existente no coincide con el bróker, restaura las credenciales correspondientes antes de volver a intentarlo.

## zh-CN

- **MQTT 5 预览版凭据。** 如果预览版的所有登录 Secret 都已丢失，`dcctl upgrade` 会在修改消息代理之前停止。如果只丢失了部分登录 Secret，请在不带 `--skip-infrastructure` 的情况下运行升级，以便在消息代理上安装替换凭据。如果现有 Secret 与消息代理中的凭据不匹配，请先恢复匹配的凭据，再重试升级。
