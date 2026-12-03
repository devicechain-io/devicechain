---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **In-place device certificate renewal.** Enable `x509RenewalEnabled` on a certificate provisioning profile. A device reconnects over MQTT with a later-expiring certificate that uses the same common name, public key and trust anchor. The profile can allow a renewal grace period or retire the old pin on the first successful grant. Inspect credentials and renewal history with GraphQL or `dcctl device credentials`. Revoking the original pin after a key compromise also withdraws its renewals. A newer certificate can supersede a replacement that has never connected.

## es

- **Renovación de certificados en el mismo dispositivo.** Habilita `x509RenewalEnabled` en un perfil de aprovisionamiento por certificado. El dispositivo vuelve a conectarse por MQTT con un certificado de caducidad posterior que conserva el mismo nombre común, clave pública y ancla de confianza. El perfil puede conceder un margen para renovar o retirar el certificado anterior tras la primera conexión autorizada. Consulta las credenciales y el historial de renovaciones con GraphQL o `dcctl device credentials`. Si se compromete una clave, revocar la credencial original también retira sus renovaciones. Un certificado más reciente puede sustituir a un reemplazo que nunca se haya conectado.

## zh-CN

- **设备证书原地续期。** 在证书注册配置中启用 `x509RenewalEnabled`。设备通过 MQTT 重新连接，出示到期时间更晚且使用相同通用名称、公钥和信任锚的证书。可为续期设置宽限期，也可在新证书首次获准连接时停用旧凭据。通过 GraphQL 或 `dcctl device credentials` 查看凭据和续期历史。密钥泄露后，撤销原始凭据也会撤销用该密钥续期的凭据。更新的证书可以替代从未获准连接的替换凭据。
