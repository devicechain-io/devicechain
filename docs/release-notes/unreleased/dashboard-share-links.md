---
section: whats-new
---

## en

- **Public dashboard share links (Preview, API only).** A tenant administrator can give anyone a
  read-only link to one published version of a dashboard, showing the device readings of one
  customer the dashboard is already shared with, without signing in. A link shows only latest
  values and bounded history (the last hour, six hours or day) of the devices and measurements
  the version names explicitly, and only from the moment the customer came to own each device.
  It expires after at most seven days (one day by default) and stops at once when it is revoked,
  when the dashboard is deleted or stops being shared with the customer, and when the person who
  created it loses the required authorities. Versions that use alarms, commands, maps, tables,
  groups, relationships or slots without a fixed device are refused. The GraphQL operations are
  `createDashboardShareLink`, `dashboardShareLinks`, `revokeDashboardShareLink` and
  `revokeDashboardShareLinks`; they require `dashboard:write` and `member:write` held by an
  unscoped member. The credential is returned once and stored only as a keyed digest; viewers
  call `POST /api/dashboard-management/public/graphql` with it as a bearer token. Share links are
  **off by default**: turn them on only after the upgrade to v1.14 has finished on every pod, not
  in the same upgrade, because a v1.13 dashboard-management pod that re-saves a dashboard's
  audience can silently end its links. Then enable them for named tenants: with `dcctl`, set
  `functionalAreas.dashboard-management.shareLinks.tenants` to a YAML list of tenant tokens in a
  file passed to `dcctl upgrade --values`; with Helm directly, set the same value, or keep
  setting `DC_DASHBOARD_SHARE_LINK_TENANTS` (a comma-separated list of tenant tokens) in
  `functionalAreas.dashboard-management.extraEnv`, which takes precedence when both are set.
  Make sure the ingress controller's CIDR ranges are trusted so viewers are rate-limited per
  client rather than as one: use `--trusted-proxies` with `dcctl upgrade`, or set
  `instance.config.infrastructure.http.trustedProxies` with Helm. After restoring a backup, set
  `DC_DASHBOARD_SHARE_LINK_EPOCH` to a new value (for example `2`) to end every link that existed
  in the backup. The console does not show share links yet.

## es

- **Enlaces públicos de paneles (Preview, solo API).** Un administrador del tenant puede dar a
  cualquiera un enlace de solo lectura a una versión publicada de un panel, que muestra las
  lecturas de los dispositivos de un cliente con el que el panel ya está compartido, sin iniciar
  sesión. Un enlace muestra solo los últimos valores y un historial acotado (la última hora, seis
  horas o un día) de los dispositivos y medidas que la versión nombra de forma explícita, y solo
  desde el momento en que el cliente pasó a ser propietario de cada dispositivo. Caduca como
  máximo a los siete días (un día por defecto) y deja de funcionar en el acto al revocarlo, al
  eliminar el panel o dejar de compartirlo con el cliente, y cuando quien lo creó pierde las
  autoridades necesarias. Se rechazan las versiones que usan alarmas, comandos, mapas, tablas,
  grupos, relaciones o ranuras sin un dispositivo fijo. Las operaciones GraphQL son
  `createDashboardShareLink`, `dashboardShareLinks`, `revokeDashboardShareLink` y
  `revokeDashboardShareLinks`; requieren `dashboard:write` y `member:write` en un miembro sin
  alcance limitado. La credencial se devuelve una sola vez y solo se guarda como un resumen con
  clave; los visitantes llaman a `POST /api/dashboard-management/public/graphql` con ella como
  token bearer. Los enlaces están **desactivados por defecto**: actívelos solo cuando la
  actualización a v1.14 haya terminado en todos los pods, no en la misma actualización, porque un
  pod v1.13 de dashboard-management que vuelva a guardar la audiencia de un panel puede terminar
  sus enlaces sin avisar. Después actívelos para tenants concretos: con `dcctl`, defina
  `functionalAreas.dashboard-management.shareLinks.tenants` como una lista YAML de tokens de
  tenant en un archivo que pase a `dcctl upgrade --values`; con Helm directamente, defina el mismo
  valor o siga configurando `DC_DASHBOARD_SHARE_LINK_TENANTS` (una lista de tokens de tenant
  separados por comas) en `functionalAreas.dashboard-management.extraEnv`, que tiene prioridad si
  se definen ambos. Asegúrese de que los rangos CIDR del controlador de ingress sean de confianza
  para limitar la tasa por cliente y no a todos como uno: use `--trusted-proxies` con
  `dcctl upgrade` o defina `instance.config.infrastructure.http.trustedProxies` con Helm. Tras
  restaurar una copia de seguridad, asigne a `DC_DASHBOARD_SHARE_LINK_EPOCH` un valor nuevo (por
  ejemplo `2`) para terminar todos los enlaces que existían en la copia. La consola aún no
  muestra los enlaces.

## zh-CN

- **仪表板公开分享链接（Preview，仅 API）。** 租户管理员可以向任何人提供一个只读链接，无需登录即可
  查看某个仪表板的一个已发布版本，显示该仪表板已共享给的某一个客户的设备读数。链接只显示该版本明确指定
  的设备和测量值的最新值及有限历史（最近一小时、六小时或一天），并且只显示从该客户拥有每台设备之时起的
  数据。链接最长七天后过期（默认一天），在被撤销、仪表板被删除或不再共享给该客户、以及创建者失去所需
  权限时立即失效。使用告警、命令、地图、表格、分组、关系或没有固定设备的插槽的版本会被拒绝。GraphQL
  操作为 `createDashboardShareLink`、`dashboardShareLinks`、`revokeDashboardShareLink` 和
  `revokeDashboardShareLinks`；需要不受范围限制的成员同时持有 `dashboard:write` 和 `member:write`。
  凭据只返回一次，并且只以带密钥的摘要形式存储；查看者以 bearer 令牌的方式携带它调用
  `POST /api/dashboard-management/public/graphql`。分享链接**默认关闭**：仅在升级到 v1.14 已在所有
  Pod 上完成之后再开启，不要在同一次升级中开启，因为 v1.13 的 dashboard-management Pod 重新保存仪表板
  受众时可能悄悄使其链接失效。然后为指定租户启用：使用 `dcctl` 时，在传给 `dcctl upgrade --values` 的
  文件中将 `functionalAreas.dashboard-management.shareLinks.tenants` 设为租户令牌的 YAML 列表；直接
  使用 Helm 时，设置同一个值，或继续在 `functionalAreas.dashboard-management.extraEnv` 中设置
  `DC_DASHBOARD_SHARE_LINK_TENANTS`（以逗号分隔的租户令牌列表），两者同时设置时以后者为准。请确保入口
  控制器的 CIDR 范围已受信任，使查看者按各自客户端而不是作为一个整体被限流：可用 `dcctl upgrade` 的
  `--trusted-proxies` 指定，或通过 Helm 设置 `instance.config.infrastructure.http.trustedProxies`。
  恢复备份后，将 `DC_DASHBOARD_SHARE_LINK_EPOCH`
  设为新值（例如 `2`），以终止备份中存在的所有链接。控制台尚未显示分享链接。
