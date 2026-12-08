---
section: before-upgrade
---

## en

- **Public dashboard share links require trusted proxies.** When
  `DC_DASHBOARD_SHARE_LINK_TENANTS` names any tenant, dashboard-management refuses to start
  unless `infrastructure.http.trustedProxies` is set, because without it every viewer behind the
  ingress shares one request allowance. The list must cover the ingress controller and any proxy
  in front of it that forwards the client address. `dcctl` uses an explicit `--trusted-proxies`
  first, and keeps that list on later upgrades; otherwise it sets the list from the cluster's pod
  range, and when it cannot read one it falls back to the list already recorded for the instance,
  or else needs `--trusted-proxies`. With Helm directly, set
  `instance.config.infrastructure.http.trustedProxies` to your ingress controller's CIDR ranges
  before enabling share links. Instances that do not enable share links are not affected.

## es

- **Los enlaces públicos de paneles requieren proxies de confianza.** Cuando
  `DC_DASHBOARD_SHARE_LINK_TENANTS` nombra algún tenant, dashboard-management se niega a arrancar
  si `infrastructure.http.trustedProxies` no está definido, porque sin él todos los espectadores
  detrás del ingress comparten una única cuota de peticiones. La lista debe cubrir el controlador
  de ingress y cualquier proxy situado delante que reenvíe la dirección del cliente. `dcctl` usa
  primero un `--trusted-proxies` explícito y conserva esa lista en las siguientes actualizaciones;
  si no se indica, define la lista a partir del rango de pods del clúster y, cuando no puede
  leerlo, recurre a la lista ya registrada para la instancia o, si no existe, necesita
  `--trusted-proxies`. Si usa Helm directamente, defina
  `instance.config.infrastructure.http.trustedProxies` con los rangos CIDR de su controlador de
  ingress antes de activar los enlaces. Las instancias que no activan los enlaces no se ven
  afectadas.

## zh-CN

- **仪表板公开分享链接需要配置受信任的代理。** 当 `DC_DASHBOARD_SHARE_LINK_TENANTS`
  列出任何租户时，如果未设置 `infrastructure.http.trustedProxies`，dashboard-management
  将拒绝启动，因为否则入口控制器后面的所有查看者会共用同一份请求配额。该列表必须覆盖入口控制器以及其前面
  转发客户端地址的任何代理。`dcctl` 优先使用显式给出的 `--trusted-proxies`，并在之后的升级中保留该列表；
  否则根据集群的 Pod 网段设置，无法读取时回退到实例已记录的列表，若也没有，则需要提供
  `--trusted-proxies`。直接使用 Helm 时，请在启用分享链接之前将
  `instance.config.infrastructure.http.trustedProxies` 设置为入口控制器的 CIDR 范围。未启用分享链接的实例不受影响。
