---
section: whats-new
---

## en

- **OpenID Connect for built-in accounts.** After all user-management replicas have upgraded, register a client for `openid` and use the configured issuer’s `/.well-known/openid-configuration` document. Request `openid` alone with S256 PKCE and a fresh nonce for each sign-in. The code exchange returns a signed ID token and a UserInfo access token without granting tenant access.

## es

- **OpenID Connect para cuentas locales.** Una vez actualizadas todas las réplicas de gestión de usuarios, registre un cliente para `openid` y consulte el documento `/.well-known/openid-configuration` del emisor configurado. Solicite solo `openid` con PKCE S256 y un nonce nuevo en cada inicio de sesión. El canje del código devuelve un token de identidad firmado y un token de acceso a UserInfo sin conceder acceso a ningún inquilino.

## zh-CN

- **内置账号支持 OpenID Connect。** 所有用户管理服务副本升级完成后，为客户端注册 `openid` 作用域，并查阅已配置的签发方提供的 `/.well-known/openid-configuration` 文档。每次登录时仅请求 `openid`，使用 S256 PKCE 和全新的 nonce。用授权码换取的令牌包括已签名的 ID 令牌和仅限 UserInfo 的访问令牌，均不授予租户访问权限。
