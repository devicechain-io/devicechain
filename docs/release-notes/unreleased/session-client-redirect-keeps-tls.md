---
section: before-upgrade
---

## en

- **The tenant session's API client no longer follows a redirect that leaves TLS.** The HTTP client a user sign-in session hands out for calls to a tenant's GraphQL endpoint no longer follows a redirect from an `https` address to an `http` address on the same host, so its access token is not sent to the `http` address; the call fails and names the redirect instead. A redirect from `http` to `https` is still followed. This applies to the client that `dcctl` and the simulators use; nothing changes on the server side. If an endpoint you give them answers with such a redirect, point it at the final `https` address instead.

## es

- **El cliente de API de la sesión de tenant ya no sigue una redirección que abandona TLS.** El cliente HTTP que entrega una sesión de inicio de sesión de usuario para las llamadas al endpoint GraphQL de un tenant ya no sigue una redirección de una dirección `https` a una dirección `http` del mismo host, por lo que su token de acceso no se envía a la dirección `http`; en su lugar, la llamada falla e indica la redirección. Una redirección de `http` a `https` se sigue aceptando. Esto se aplica al cliente que usan `dcctl` y los simuladores; en el servidor no cambia nada. Si un endpoint que les indicas responde con una redirección así, usa directamente la dirección `https` final.

## zh-CN

- **租户会话的 API 客户端不再跟随离开 TLS 的重定向。** 用户登录会话为调用租户 GraphQL 端点而提供的 HTTP 客户端，不再跟随从 `https` 地址到同一主机上 `http` 地址的重定向，因此其访问令牌不会被发送到该 `http` 地址；调用会失败并指出该重定向。从 `http` 到 `https` 的重定向仍会被跟随。此变更适用于 `dcctl` 和模拟器使用的客户端，服务器端没有任何变化。如果你提供给它们的端点返回这样的重定向，请直接使用最终的 `https` 地址。
