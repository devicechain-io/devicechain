---
section: before-upgrade
---

## en

- **Internal service calls and the user sign-in client no longer follow redirects with a credential.** The calls one area makes to another, which carry a service token, and the call that obtains that token, now report a redirect as a failed call instead of following it. The user sign-in client that `dcctl` and the simulators use still follows a redirect that stays on the same host name (for example from `http` to `https`), but refuses one to a different host instead of sending the sign-in or the access token there. No in-cluster endpoint redirects these calls, so nothing needs to change unless an instance address you give `dcctl` answers with a redirect to another host; point it at the final address instead.

## es

- **Las llamadas internas entre servicios y el cliente de inicio de sesión de usuario ya no siguen redirecciones con una credencial.** Las llamadas que un área hace a otra, que llevan un token de servicio, y la llamada que obtiene ese token, ahora informan una redirección como una llamada fallida en lugar de seguirla. El cliente de inicio de sesión de usuario que usan `dcctl` y los simuladores sigue aceptando una redirección que permanece en el mismo nombre de host (por ejemplo de `http` a `https`), pero rechaza una hacia otro host en lugar de enviar allí el inicio de sesión o el token de acceso. Ningún endpoint dentro del clúster redirige estas llamadas, así que no hay que cambiar nada salvo que una dirección de instancia que indiques a `dcctl` responda con una redirección a otro host; en ese caso, usa directamente la dirección final.

## zh-CN

- **内部服务调用和用户登录客户端不再携带凭据跟随重定向。** 一个功能区对另一个功能区的调用（携带服务令牌）以及获取该令牌的调用，现在会把重定向报告为调用失败，而不会跟随。`dcctl` 和模拟器使用的用户登录客户端仍会跟随停留在同一主机名上的重定向（例如从 `http` 到 `https`），但会拒绝指向其他主机的重定向，而不会把登录信息或访问令牌发送到那里。集群内没有任何端点会重定向这些调用，因此无需改动；除非你提供给 `dcctl` 的实例地址返回指向其他主机的重定向，此时请直接使用最终地址。
