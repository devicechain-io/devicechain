---
section: whats-new
---

## en

- **SAML connections (Preview, off by default).** An operator can now prepare a SAML identity provider for one tenant through the administration API. `createSamlConnection` reads the provider's metadata and trusts nothing in it: each signing certificate waits until a person confirms its fingerprint with `confirmSamlCertificate`, and the sign-in address until `approveSamlEndpoint`. New metadata can bring in a second certificate beside the first, and `retireSamlCertificate` withdraws one for good. `samlServiceProvider` returns what the provider's own settings need: our entity ID, our answer address and our metadata. **Signing in through a SAML connection is not available yet.** To try the settings, set the environment variable `DC_SAML_PREVIEW` to `true` on user-management, and only after every pod runs this release: a pod of an earlier release cannot sign anybody in through a SAML connection, but its administration API can still change or delete one. OpenID Connect connections work exactly as before, during the upgrade too.

## es

- **Conexiones SAML (Preview, desactivadas de forma predeterminada).** Un operador ya puede preparar un proveedor de identidad SAML para un inquilino mediante la API de administración. `createSamlConnection` lee los metadatos del proveedor y no confía en nada de lo que contienen: cada certificado de firma espera hasta que una persona confirma su huella digital con `confirmSamlCertificate`, y la dirección de inicio de sesión hasta `approveSamlEndpoint`. Unos metadatos nuevos pueden aportar un segundo certificado junto al primero, y `retireSamlCertificate` retira uno definitivamente. `samlServiceProvider` devuelve lo que necesita la configuración del proveedor: nuestro identificador de entidad, nuestra dirección de respuesta y nuestros metadatos. **Todavía no es posible iniciar sesión a través de una conexión SAML.** Para probar la configuración, asigna `true` a la variable de entorno `DC_SAML_PREVIEW` en user-management, y solo cuando todos los pods ejecuten esta versión: un pod de una versión anterior no puede iniciar la sesión de nadie a través de una conexión SAML, pero su API de administración todavía puede cambiarla o eliminarla. Las conexiones OpenID Connect funcionan exactamente igual que antes, también durante la actualización.

## zh-CN

- **SAML 连接（Preview，默认关闭）。** 运维人员现在可以通过管理 API 为一个租户准备 SAML 身份提供方。`createSamlConnection` 读取提供方的元数据，但不信任其中的任何内容：每个签名证书都要等到有人用 `confirmSamlCertificate` 确认其指纹，登录地址则要等到 `approveSamlEndpoint` 批准。新的元数据可以在第一个证书之外带来第二个证书，`retireSamlCertificate` 则永久撤销一个证书。`samlServiceProvider` 返回在提供方一侧进行设置所需的内容：我方的实体 ID、应答地址和元数据。**目前还不能通过 SAML 连接登录。** 如需试用这些设置，请在 user-management 上将环境变量 `DC_SAML_PREVIEW` 设为 `true`，并且只能在所有 Pod 都运行此版本之后进行：旧版本的 Pod 无法让任何人通过 SAML 连接登录，但其管理 API 仍可以更改或删除它。OpenID Connect 连接的行为与之前完全相同，升级期间也是如此。
