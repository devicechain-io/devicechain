---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **In-place device certificate renewal.** Enable renewal on a certificate provisioning profile with the Preview GraphQL mutation `setProvisioningProfileRenewal`. A device reconnects over MQTT with a later-expiring certificate that uses the same common name, public key and trust anchor. The profile can allow a renewal grace period or retire the old pin on the first successful grant. Inspect credentials and renewal history with GraphQL or `dcctl device credentials`. Revoking the original pin after a key compromise also withdraws its renewals. A later-expiring certificate can supersede a replacement that has never connected. A deleted pin can be restored only by explicit operator enrollment. During an upgrade, a staged pin is refused until a new callout confirms its admission through the broker. Early retirement disconnects sessions identified by the old credential generation. Sessions established by older callouts expire on their existing schedule.

## es

- **Renovación de certificados en el mismo dispositivo.** Habilita la renovación en un perfil de aprovisionamiento por certificado con la mutación GraphQL en vista previa `setProvisioningProfileRenewal`. El dispositivo vuelve a conectarse por MQTT con un certificado de caducidad posterior que conserva el mismo nombre común, clave pública y ancla de confianza. El perfil puede conceder un margen para renovar o retirar el certificado anterior tras la primera conexión autorizada. Consulta las credenciales y el historial de renovaciones con GraphQL o `dcctl device credentials`. Si se compromete una clave, revocar la credencial original también retira sus renovaciones. Un certificado con fecha de caducidad posterior puede sustituir a un reemplazo que nunca se haya conectado. Solo un operador puede volver a inscribir una credencial eliminada. Durante una actualización, la credencial pendiente se rechaza hasta que un servicio actualizado confirme su admisión con el bróker. La retirada anticipada cierra las sesiones identificadas con la generación anterior de la credencial. Las sesiones abiertas por versiones anteriores caducan en el plazo previsto.

## zh-CN

- **设备证书原地续期。** 调用预览版 GraphQL 变更操作 `setProvisioningProfileRenewal` 为证书注册配置启用续期。设备通过 MQTT 重新连接，出示到期时间更晚且使用相同通用名称、公钥和信任锚的证书。可为续期设置宽限期，也可在新证书首次获准连接时停用旧凭据。通过 GraphQL 或 `dcctl device credentials` 查看凭据和续期历史。密钥泄露后，撤销原始凭据也会撤销用该密钥续期的凭据。到期时间更晚的证书可以替代从未获准连接的替换凭据。已删除的凭据只能由操作员显式重新注册。滚动升级期间，待启用的凭据会被拒绝，直到新版本认证服务通过代理确认接入。提前停用旧凭据时，只会断开标记为该旧凭据版本的会话。旧版本认证服务建立的会话仍按原定时间过期。
