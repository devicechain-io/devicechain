---
section: before-upgrade
---

## en

- **Send a scope with each OAuth resource.** From v1.18, you can set the Helm value `functionalAreas.user-management.unscopedClientCredentials` to `enforce` to refuse `client_credentials` requests that specify a `resource` without a `scope`. You can set it during the upgrade to v1.18 or later. It takes effect as each user-management pod is replaced with a v1.18 pod, so refusal is reliable only after every serving user-management replica enforces. Tokens already issued stay valid until they expire. Keeping user-management on an older image, or rolling it back, restores issuance. The setting is kept on the instance in its cluster, so pass your values file again when you restore to a fresh cluster. Migrate callers now because v2.0 refuses these requests by default. In the default `observe` mode, track the remaining requests with `devicechain_usermanagement_oauth_unscoped_client_credentials_total` and find each `client_id` in the warning log.

## es

- **Envía un ámbito con cada recurso de OAuth.** Desde v1.18 puedes configurar el valor de Helm `functionalAreas.user-management.unscopedClientCredentials` como `enforce` para rechazar las solicitudes de `client_credentials` que indiquen un `resource` sin un `scope`. Puedes hacerlo durante la actualización a v1.18 o después. Surte efecto a medida que cada pod de user-management se sustituye por uno de v1.18, así que el rechazo solo es fiable cuando todas las réplicas de user-management que atienden solicitudes lo aplican. Los tokens ya emitidos siguen siendo válidos hasta que caducan. Mantener user-management en una imagen anterior, o revertirlo, vuelve a permitir la emisión. El ajuste se guarda en la instancia, dentro de su clúster, así que vuelve a pasar tu archivo de valores cuando restaures en un clúster nuevo. Actualiza los clientes ahora porque v2.0 rechazará estas solicitudes de forma predeterminada. En el modo predeterminado `observe`, usa el contador `devicechain_usermanagement_oauth_unscoped_client_credentials_total` para saber cuántas solicitudes quedan y busca cada `client_id` en el registro de advertencias.

## zh-CN

- **指定 OAuth 资源时请同时指定作用域。** 从 v1.18 起，可以将 Helm 值 `functionalAreas.user-management.unscopedClientCredentials` 设为 `enforce`，拒绝指定了 `resource` 却未指定 `scope` 的 `client_credentials` 请求。可以在升级到 v1.18 时设置，也可以之后再设置。每个 user-management Pod 替换为 v1.18 Pod 后，该设置即在其上生效，因此只有当所有提供服务的 user-management 副本都启用后，拒绝才可靠。已签发的令牌在过期前一直有效。让 user-management 继续使用旧镜像或将其回滚，会恢复签发。该设置保存在集群内的实例上，因此恢复到新集群时请重新传入你的 values 文件。v2.0 将默认拒绝此类请求，请立即更新调用方。在默认的 `observe` 模式下，可通过 `devicechain_usermanagement_oauth_unscoped_client_credentials_total` 计数器跟踪此类请求的数量，并在警告日志中查找对应的 `client_id`。
