---
section: before-upgrade
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
---

## en

- **Safer dcctl error output.** When signing in or making GraphQL requests, dcctl no longer repeats server-supplied error text, which could echo request contents such as credentials. An error still names the endpoint, the HTTP status and the GraphQL error code, with a fixed description for the codes dcctl recognises. A script that matched a server's message in dcctl's output should match the error code instead.

## es

- **Mensajes de error de dcctl más seguros.** Al iniciar sesión o realizar solicitudes GraphQL, dcctl ya no repite el texto de error que envía el servidor, que podía reproducir el contenido de la solicitud, como las credenciales. Un error sigue indicando el endpoint, el estado HTTP y el código de error de GraphQL, con una descripción fija para los códigos que dcctl reconoce. Un script que buscaba el mensaje del servidor en la salida de dcctl debe buscar el código de error.

## zh-CN

- **dcctl 错误输出更安全。** 在登录或发出 GraphQL 请求时，dcctl 不再重复服务器返回的错误文本，因为这些文本可能回显请求内容（例如凭据）。错误仍会给出端点、HTTP 状态和 GraphQL 错误代码，并为 dcctl 可识别的代码显示固定说明。在 dcctl 输出中匹配服务器消息的脚本应改为匹配错误代码。
