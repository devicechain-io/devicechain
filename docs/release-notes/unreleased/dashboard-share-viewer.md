---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Public dashboard viewer (Preview).** Anyone holding a share link can now open a published
  dashboard in a browser without signing in. Create the link through the dashboard API, then send
  the recipient your instance's address followed by `/dash/share.html#` and the link's credential.
  The page is read-only, cannot be embedded in another site, and removes the credential from the
  address bar once it has read it, so reloading the page needs the original link. **Refresh**
  reads the latest values and checks the link again: a revoked or expired link shows as
  unavailable. A link keeps showing the version it was created for, so to stop sharing a widget
  after republishing, revoke the link.

## es

- **Visor público de paneles (versión preliminar).** Quien tenga un enlace compartido puede abrir
  un panel publicado en el navegador sin iniciar sesión. Crea el enlace con la API de paneles y
  envía al destinatario la dirección de tu instancia seguida de `/dash/share.html#` y la credencial
  del enlace. La página es de solo lectura, no se puede insertar en otro sitio y quita la
  credencial de la barra de direcciones después de leerla, así que para recargar la página hace
  falta el enlace original. **Actualizar** lee los valores más recientes y vuelve a comprobar el
  enlace: un enlace revocado o caducado aparece como no disponible. Un enlace sigue mostrando la
  versión para la que se creó, así que, para dejar de compartir un widget después de volver a
  publicar, revoca el enlace.

## zh-CN

- **公开仪表板查看器（预览）。** 持有分享链接的任何人现在都可以在浏览器中打开已发布的仪表板，
  无需登录。通过仪表板 API 创建链接，然后将实例地址加上 `/dash/share.html#` 和链接凭据发给接收者。
  该页面为只读，不能嵌入其他网站，并会在读取凭据后将其从地址栏中移除，因此重新加载页面需要使用原始链接。
  **刷新**会读取最新数值并再次检查链接：已撤销或已过期的链接会显示为不可用。链接始终显示创建时对应的版本，
  因此重新发布后若要停止分享某个小组件，请撤销该链接。
