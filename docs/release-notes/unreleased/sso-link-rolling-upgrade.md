---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Single sign-on account linking.** If you still have an account-linking URL started before v1.15, start the link again in the browser that will complete it. Links started on v1.15 can finish during the v1.16 rollout in that same browser within the usual ten-minute window.
- **Single sign-on code redemption.** A sign-in code is rejected if it carries only one of its two bindings, the account link and the session epoch. Before issuing a token, user-management checks the current identity and its system roles. A removed system role is omitted from the new token, and an identity that now holds a system role cannot redeem a code through a tenant SSO connection.

## es

- **Vinculación de cuentas de inicio de sesión único.** Si aún tienes una URL de vinculación generada antes de la v1.15, vuelve a iniciar la vinculación en el navegador donde la completarás. Las vinculaciones iniciadas en la v1.15 pueden completarse durante el despliegue de la v1.16 en ese mismo navegador, dentro del plazo habitual de diez minutos.
- **Canje de códigos de inicio de sesión único.** Se rechaza el código si solo está vinculado a uno de estos dos datos, el vínculo de la cuenta y la época de la sesión. Antes de emitir un token, user-management comprueba el estado actual de la identidad y sus roles de sistema. Si se ha retirado un rol de sistema, este queda fuera del nuevo token. Si la identidad ahora tiene un rol de sistema, no puede canjear el código mediante una conexión SSO del inquilino.

## zh-CN

- **单点登录账户关联。** 如果你仍持有在 v1.15 之前生成的账户关联链接，请在将用于完成关联的浏览器中重新发起关联。在 v1.15 中发起的关联，可在 v1.16 滚动升级期间于同一浏览器中完成，有效期仍为十分钟。
- **单点登录代码兑换。** 登录代码应同时绑定账户关联和会话纪元；如果只绑定了其中一项，该代码会被拒绝。签发令牌前，user-management 会检查当前身份状态及其系统角色。已撤销的系统角色不会出现在新令牌中。如果该身份当前拥有系统角色，就无法通过租户的单点登录连接兑换代码。
