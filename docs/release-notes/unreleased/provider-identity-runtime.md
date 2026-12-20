---
section: whats-new
---

## en

- **Fleet provider identity (Preview).** Browser sign-in is switched off. The separate identity service is off by default. Fleet operators can deploy it with the fleet Helm chart and retrieve its public verification keys at `/oauth/jwks`. It uses its own database and broker and starts with no accounts. The chart supplies only the issuer, so it does not serve the OpenID Connect sign-in endpoints, which require a configured, previously registered client. The fleet API still uses its configured public key to verify identity tokens.

## es

- **Identidad del proveedor de flota (versión preliminar).** El inicio de sesión en el navegador está desactivado. El servicio de identidad independiente también está desactivado de forma predeterminada. Los operadores de flota pueden desplegarlo con el chart de Helm de flota y consultar sus claves públicas de verificación en `/oauth/jwks`. Usa su propia base de datos y su propio servicio de mensajería, y arranca sin cuentas. El chart solo configura el emisor, por lo que no expone los endpoints de inicio de sesión de OpenID Connect. Esos endpoints requieren un cliente registrado de antemano y configurado en el servicio. La API de flota sigue verificando los tokens de identidad con la clave pública que tiene configurada.

## zh-CN

- **设备群提供商的身份服务（预览版）。** 浏览器登录尚未开放，独立身份服务默认关闭。设备群运维人员可通过设备群 Helm Chart 部署这项服务，并从 `/oauth/jwks` 获取验签公钥。服务使用独立的数据库和消息代理，启动时没有任何账号。Chart 只配置签发方，因此不会提供 OpenID Connect 登录端点。这些端点要求事先注册客户端，并在服务中配置该客户端。设备群 API 仍使用已配置的公钥验证身份令牌。
