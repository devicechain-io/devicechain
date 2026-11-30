---
section: before-upgrade
---

## en

- **The `full` profile now deploys the automation area (Preview).** It is the home of the intent layer, whose resource and operations are described in the declared-intents note. Alongside them it serves `automationInfo` (the limits intents are held to, the compiler build, and that intents may not act on devices) to a holder of `intent:read`, which no role grants by default. It holds no broker login; its only contact with the broker is an anonymous check, described in the broker-boundary note. The `default`, `telemetry` and `ingest-only` profiles do not deploy it; `dcctl enable-area <provider> <instance> automation` adds it to any instance.
  - **A `full` instance gains it on upgrade**, and with it one more connection pool on the shared relational store. An upgrade checks that need before it changes anything: on a store that has no room for the extra connections, `dcctl upgrade` of a `full` instance is refused with the area named among the connections it needs, and nothing is changed. Raise the store's connection budget, or set `enabledFunctionalAreas` without `automation`, and run the upgrade again.
  - **Its pod mints service tokens with a credential of its own**, in the Secret `dci-<id>-mint-automation` (key `credential`, at least 32 characters). `dcctl` writes it. An install that manages its own Secrets must create it, or name another in `instance.areaMintSecrets`, or leave `automation` out of `enabledFunctionalAreas`; otherwise the automation pod cannot start and `helm upgrade --wait` times out. user-management's Deployment rolls once to mount it.
  - The area refuses every request while it cannot confirm with user-management that the tenant is active. During the upgrade, until user-management has rolled, it answers `DEPENDENCY_UNAVAILABLE`.
  - The area holds no broker login, so it is refused on an instance whose message broker does not authenticate its clients; the reduced-configuration note describes the refusal.

## es

- **El perfil `full` ahora despliega el área de automatización (vista previa).** Es la base de la capa de intenciones, cuyo recurso y operaciones se describen en la nota de intenciones declaradas. Además ofrece `automationInfo` (los límites que se aplican a las intenciones, la compilación del compilador y que las intenciones no pueden actuar sobre los dispositivos) a quien tenga `intent:read`, que ningún rol concede por defecto. No tiene credencial de broker; su único contacto con el broker es una comprobación anónima, descrita en la nota sobre la frontera del broker. Los perfiles `default`, `telemetry` e `ingest-only` no la despliegan; `dcctl enable-area <provider> <instance> automation` la añade a cualquier instancia.
  - **Una instancia `full` la recibe al actualizarse**, y con ella un grupo de conexiones más en el almacén relacional compartido. La actualización comprueba esa necesidad antes de cambiar nada: en un almacén sin espacio para las conexiones adicionales, `dcctl upgrade` de una instancia `full` se rechaza nombrando el área entre las conexiones que necesita, y no se cambia nada. Aumente el presupuesto de conexiones del almacén, o defina `enabledFunctionalAreas` sin `automation`, y vuelva a ejecutar la actualización.
  - **Su pod obtiene tokens de servicio con una credencial propia**, en el Secret `dci-<id>-mint-automation` (clave `credential`, de al menos 32 caracteres). `dcctl` lo escribe. Una instalación que gestiona sus propios Secrets debe crearlo, o nombrar otro en `instance.areaMintSecrets`, o dejar `automation` fuera de `enabledFunctionalAreas`; de lo contrario el pod de automatización no puede arrancar y `helm upgrade --wait` agota el tiempo de espera. El Deployment de user-management se reinicia una vez para montarlo.
  - El área rechaza todas las solicitudes mientras no puede confirmar con user-management que el inquilino está activo. Durante la actualización, hasta que user-management se haya renovado, responde `DEPENDENCY_UNAVAILABLE`.
  - El área no tiene credencial de broker, por lo que se rechaza en una instancia cuyo broker de mensajes no autentique a sus clientes; la nota de configuración reducida describe el rechazo.

## zh-CN

- **`full` 配置文件现在会部署自动化区域（预览）。** 它是意图层的所在。其资源和操作见“声明式意图”说明。除此之外，它还为持有 `intent:read` 的调用方提供 `automationInfo`（意图所受的限制、编译器构建版本，以及意图不能对设备执行操作），而默认没有任何角色授予 `intent:read`。它不持有消息代理登录凭据；它与消息代理的唯一接触是一次匿名检查，见“消息代理边界”说明。`default`、`telemetry` 和 `ingest-only` 配置文件不会部署它；`dcctl enable-area <provider> <instance> automation` 可将其添加到任何实例。
  - **`full` 实例在升级时会获得该区域**，并因此在共享关系存储上多占用一个连接池。升级会在更改任何内容之前检查这一需求：如果存储没有空间容纳额外的连接，`full` 实例的 `dcctl upgrade` 会被拒绝，拒绝信息会在所需连接中列出该区域，并且不会更改任何内容。请提高存储的连接预算，或将 `enabledFunctionalAreas` 设置为不含 `automation`，然后重新运行升级。
  - **它的 Pod 使用自己的凭据获取服务令牌**，凭据位于 Secret `dci-<id>-mint-automation`（键 `credential`，至少 32 个字符）中。`dcctl` 会写入该 Secret。自行管理 Secret 的安装必须创建它，或在 `instance.areaMintSecrets` 中指定另一个，或在 `enabledFunctionalAreas` 中不包含 `automation`；否则自动化 Pod 无法启动，`helm upgrade --wait` 会超时。user-management 的 Deployment 会为挂载它而滚动一次。
  - 在无法通过 user-management 确认租户处于活动状态时，该区域会拒绝所有请求。升级期间，在 user-management 完成滚动之前，它会返回 `DEPENDENCY_UNAVAILABLE`。
  - 该区域不持有消息代理登录凭据，因此在消息代理不对客户端进行身份验证的实例上会被拒绝；该拒绝的说明见精简配置那条说明。
