---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Safer `dcctl upgrade` retries.** The upgrade publishes the broker certificate expiry only after every broker reports the expiry in the Secret. If a previous run skipped the restart and brokers still serve the old certificate, restart the broker StatefulSet and retry the upgrade. After a failed Helm release, `dcctl` confirms it still holds the cluster lease before each recovery restart of a service Deployment.

## es

- **Reintentos más seguros de `dcctl upgrade`.** La actualización solo publica la fecha de caducidad del certificado del bróker cuando todos los brókeres informan de la fecha que figura en el Secret. Si una ejecución anterior omitió el reinicio y los brókeres siguen sirviendo el certificado anterior, reinicie el StatefulSet del bróker y vuelva a iniciar la actualización. Si falla la aplicación del release de Helm, `dcctl` confirma que sigue manteniendo el arrendamiento del clúster antes de cada reinicio de recuperación de un Deployment de servicio.

## zh-CN

- **更安全地重试 `dcctl upgrade`。** 只有所有代理报告的证书到期时间都与 Secret 中的证书一致时，升级才会发布该到期时间。如果上次运行跳过了重启，代理仍在提供旧证书，请重启代理的 StatefulSet，然后重试升级。Helm 发布失败后，`dcctl` 会在为恢复而重启每个服务 Deployment 前确认自己仍持有集群租约。
