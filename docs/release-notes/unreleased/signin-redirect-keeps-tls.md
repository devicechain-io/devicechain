---
section: before-upgrade
---

## en

- **The user sign-in client no longer follows a redirect that leaves TLS.** A sign-in or token refresh sent to an `https` address is no longer re-sent to an `http` address on the same host when the server answers with a redirect; the call fails and names the redirect instead. A redirect from `http` to `https` is still followed. This applies to the sign-in client that `dcctl` and the simulators use; nothing changes on the server side. If an instance address you give `dcctl` answers with such a redirect, point it at the final `https` address instead.

## es

- **El cliente de inicio de sesión de usuario ya no sigue una redirección que abandona TLS.** Un inicio de sesión o una renovación de token enviados a una dirección `https` ya no se reenvían a una dirección `http` del mismo host cuando el servidor responde con una redirección; en su lugar, la llamada falla e indica la redirección. Una redirección de `http` a `https` se sigue aceptando. Esto se aplica al cliente de inicio de sesión que usan `dcctl` y los simuladores; en el servidor no cambia nada. Si una dirección de instancia que indicas a `dcctl` responde con una redirección así, usa directamente la dirección `https` final.

## zh-CN

- **用户登录客户端不再跟随离开 TLS 的重定向。** 发送到 `https` 地址的登录或令牌刷新请求，在服务器返回重定向时，不再被重新发送到同一主机上的 `http` 地址；调用会失败并指出该重定向。从 `http` 到 `https` 的重定向仍会被跟随。此变更适用于 `dcctl` 和模拟器使用的登录客户端，服务器端没有任何变化。如果你提供给 `dcctl` 的实例地址返回这样的重定向，请直接使用最终的 `https` 地址。
