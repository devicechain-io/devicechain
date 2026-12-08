---
section: before-upgrade
---

## en

- **Turn dashboard share links on after the upgrade, for named tenants.** Share links are off by
  default. Turn them on only after the upgrade to v1.14 has finished on every pod, not in the same
  upgrade, because a v1.13 dashboard-management pod that re-saves a dashboard's audience can
  silently end its links. Then enable them for named tenants: with `dcctl`, set
  `functionalAreas.dashboard-management.shareLinks.tenants` to a YAML list of tenant tokens in a
  file passed to `dcctl upgrade --values`; with Helm directly, set the same value, or keep
  setting `DC_DASHBOARD_SHARE_LINK_TENANTS` (a comma-separated list of tenant tokens) in
  `functionalAreas.dashboard-management.extraEnv`, which takes precedence when both are set. On
  `dcctl upgrade`, `--values` replaces the overlay recorded on the instance, so include every
  existing tuning value you want to keep in the file you pass. Enabling sharing also requires
  trusted proxies and reaches device-management and event-management on TCP 8082; see the
  separate notes on both. After restoring a backup, set `DC_DASHBOARD_SHARE_LINK_EPOCH` to a new
  value (for example `2`) before reopening links, to end every link that existed in the backup.
  Set it with Helm through `functionalAreas.dashboard-management.extraEnv`; the `dcctl --values`
  overlay does not accept `extraEnv`.

## es

- **Active los enlaces públicos de paneles después de la actualización, para tenants concretos.**
  Los enlaces están desactivados por defecto. Actívelos solo cuando la actualización a v1.14 haya
  terminado en todos los pods, no en la misma actualización, porque un pod v1.13 de
  dashboard-management que vuelva a guardar la audiencia de un panel puede terminar sus enlaces
  sin avisar. Después actívelos para tenants concretos: con `dcctl`, defina
  `functionalAreas.dashboard-management.shareLinks.tenants` como una lista YAML de tokens de
  tenant en un archivo que pase a `dcctl upgrade --values`; con Helm directamente, defina el mismo
  valor o siga configurando `DC_DASHBOARD_SHARE_LINK_TENANTS` (una lista de tokens de tenant
  separados por comas) en `functionalAreas.dashboard-management.extraEnv`, que tiene prioridad si
  se definen ambos. En `dcctl upgrade`, `--values` reemplaza el overlay registrado en la
  instancia, así que incluya en el archivo todos los ajustes existentes que quiera conservar.
  Activar los enlaces también requiere proxies de confianza y alcanza device-management y
  event-management por el puerto TCP 8082; consulte las notas aparte sobre ambos. Tras restaurar
  una copia de seguridad, asigne a `DC_DASHBOARD_SHARE_LINK_EPOCH` un valor nuevo (por ejemplo `2`)
  antes de volver a abrir los enlaces, para terminar todos los enlaces que existían en la copia.
  Con Helm se define mediante `functionalAreas.dashboard-management.extraEnv`; el overlay de
  `dcctl --values` no acepta `extraEnv`.

## zh-CN

- **在升级之后为指定租户开启仪表板分享链接。** 分享链接默认关闭。仅在升级到 v1.14 已在所有 Pod 上完成之后
  再开启，不要在同一次升级中开启，因为 v1.13 的 dashboard-management Pod 重新保存仪表板受众时可能悄悄使其
  链接失效。然后为指定租户启用：使用 `dcctl` 时，在传给 `dcctl upgrade --values` 的文件中将
  `functionalAreas.dashboard-management.shareLinks.tenants` 设为租户令牌的 YAML 列表；直接使用 Helm 时，
  设置同一个值，或继续在 `functionalAreas.dashboard-management.extraEnv` 中设置
  `DC_DASHBOARD_SHARE_LINK_TENANTS`（以逗号分隔的租户令牌列表），两者同时设置时以后者为准。使用
  `dcctl upgrade` 时，`--values` 会替换实例上已记录的覆盖文件，因此请在所传文件中包含所有要保留的现有调优
  值。启用分享还需要受信任的代理，并会涉及 device-management 和 event-management 的 TCP 8082 端口；请参见
  关于这两者的单独说明。恢复备份后，在重新开放链接之前，将 `DC_DASHBOARD_SHARE_LINK_EPOCH` 设为新值
  （例如 `2`），以终止备份中存在的所有链接。使用 Helm 时通过
  `functionalAreas.dashboard-management.extraEnv` 设置；`dcctl --values` 覆盖文件不接受 `extraEnv`。
