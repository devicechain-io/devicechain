---
section: whats-new
order: 610
---

## en

- **Client SDK session changes and request cancellation.** `@devicechain/client` accepts an `AbortSignal` in `RequestOptions.signal`. Setting a different access-token getter clears the schema cache. If your app keeps the same getter when users sign in, sign out or switch tenants, call `invalidateAuthSession()`. Use `getAuthSessionGeneration()` to read the current session generation and `subscribeAuthSession()` to watch for changes. When schema negotiation is enabled, authenticated schema discovery has a 15-second deadline.

## es

- **Cambios de sesión y cancelación de solicitudes en el SDK de cliente.** `@devicechain/client` acepta un `AbortSignal` en `RequestOptions.signal`. Configurar una función distinta para obtener el token de acceso limpia la caché del esquema. Si tu aplicación conserva la misma función al iniciar o cerrar sesión o cambiar de inquilino, llama a `invalidateAuthSession()`. Usa `getAuthSessionGeneration()` para leer la generación de sesión actual y `subscribeAuthSession()` para recibir avisos de cambios. Cuando se habilita la negociación de esquemas, la detección autenticada del esquema tiene un plazo de 15 segundos.

## zh-CN

- **客户端 SDK 的会话变更和请求取消。** `@devicechain/client` 的 `RequestOptions.signal` 接受 `AbortSignal`。更换访问令牌获取函数会清除架构缓存。如果应用在用户登录、退出或切换租户时继续使用同一函数，请调用 `invalidateAuthSession()`。使用 `getAuthSessionGeneration()` 读取当前会话代数，使用 `subscribeAuthSession()` 监听变更。启用架构协商后，经过身份验证的架构探测限时 15 秒。
