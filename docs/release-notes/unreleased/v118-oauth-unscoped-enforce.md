---
section: before-upgrade
---

## en

- **Send a scope with each OAuth resource.** In v1.18, you can set `unscopedClientCredentials: enforce` under `tokenAudience` to refuse `client_credentials` requests that specify a `resource` without a `scope`. Wait until every pod runs v1.18 before enabling it. A v1.17 pod cannot start with this value. Migrate callers now because v2.0 refuses these requests by default. In the default `observe` mode, track the remaining requests with `devicechain_usermanagement_oauth_unscoped_client_credentials_total` and find each `client_id` in the warning log.

## es

- **Envía un ámbito con cada recurso de OAuth.** En v1.18 puedes configurar `unscopedClientCredentials: enforce` en `tokenAudience` para rechazar las solicitudes de `client_credentials` que indiquen un `resource` sin un `scope`. Espera a que todos los pods ejecuten v1.18 antes de activarlo. Los pods de v1.17 no pueden arrancar con este valor. Actualiza los clientes ahora porque v2.0 rechazará estas solicitudes de forma predeterminada. En el modo predeterminado `observe`, usa el contador `devicechain_usermanagement_oauth_unscoped_client_credentials_total` para saber cuántas solicitudes quedan y busca cada `client_id` en el registro de advertencias.

## zh-CN

- **指定 OAuth 资源时请同时指定作用域。** 从 v1.18 起，可以在 `tokenAudience` 下设置 `unscopedClientCredentials: enforce`，拒绝指定了 `resource` 却未指定 `scope` 的 `client_credentials` 请求。请等所有 Pod 都升级到 v1.18 后再启用此设置，否则 v1.17 的 Pod 将无法启动。v2.0 将默认拒绝此类请求，请立即更新调用方。在默认的 `observe` 模式下，可通过 `devicechain_usermanagement_oauth_unscoped_client_credentials_total` 计数器跟踪此类请求的数量，并在警告日志中查找对应的 `client_id`。
