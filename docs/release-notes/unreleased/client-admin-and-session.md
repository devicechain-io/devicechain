---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **`@devicechain/client`.** Use the new `outbound-connectors/admin` area for connector usage queries. It uses the identity token by default. To stop requests after sign-out or a tenant switch, pass an optional `RequestOptions.ownsSession` callback that returns `true` only while the original session is current. The client checks it before each fetch, including schema discovery and retries after HTTP 401. Returning `false` stops that fetch with `session changed`.

## es

- **`@devicechain/client`.** Usa la nueva área `outbound-connectors/admin` para consultar el uso de los conectores. Utiliza el token de identidad de forma predeterminada. Para detener las solicitudes tras cerrar sesión o cambiar de inquilino, proporciona la función opcional `RequestOptions.ownsSession` y haz que devuelva `true` solo mientras la sesión original siga siendo la actual. El cliente la consulta antes de cada envío, incluidos el descubrimiento del esquema y los reintentos tras un HTTP 401. Si devuelve `false`, se cancela ese envío con el error `session changed`.

## zh-CN

- **`@devicechain/client`。** 使用新增的 `outbound-connectors/admin` 区域查询连接器用量。该区域默认使用身份令牌。若要在退出登录或切换租户后停止发送请求，可传入可选回调 `RequestOptions.ownsSession`，仅当原会话仍是当前会话时才返回 `true`。客户端会在每次发送请求前调用它，包括发现架构和收到 HTTP 401 后重试时。如果返回 `false`，客户端会停止本次发送并报错 `session changed`。
