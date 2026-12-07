---
section: whats-new
---

## en

- **Public dashboard share links require trusted proxies.** When
  `DC_DASHBOARD_SHARE_LINK_TENANTS` names any tenant, dashboard-management refuses to start
  unless `infrastructure.http.trustedProxies` is set, because without it every viewer behind the
  ingress shares one request allowance. `dcctl` sets it from the cluster's pod range, or from
  `--trusted-proxies` when it cannot read one. With Helm directly, set
  `instance.config.infrastructure.http.trustedProxies` to your ingress controller's CIDR ranges
  before enabling share links. Instances that do not enable share links are not affected.

## es

- **Los enlaces públicos de paneles requieren proxies de confianza.** Cuando
  `DC_DASHBOARD_SHARE_LINK_TENANTS` nombra algún tenant, dashboard-management se niega a arrancar
  si `infrastructure.http.trustedProxies` no está definido, porque sin él todos los espectadores
  detrás del ingress comparten una única cuota de peticiones. `dcctl` lo define a partir del rango
  de pods del clúster, o de `--trusted-proxies` cuando no puede leerlo. Si usa Helm directamente,
  defina `instance.config.infrastructure.http.trustedProxies` con los rangos CIDR de su
  controlador de ingress antes de activar los enlaces. Las instancias que no activan los enlaces
  no se ven afectadas.

## zh-CN

- **仪表板公开分享链接需要配置受信任的代理。** 当 `DC_DASHBOARD_SHARE_LINK_TENANTS`
  列出任何租户时，如果未设置 `infrastructure.http.trustedProxies`，dashboard-management
  将拒绝启动，因为否则入口控制器后面的所有查看者会共用同一份请求配额。`dcctl` 会根据集群的
  Pod 网段设置该值，无法读取时请使用 `--trusted-proxies`。直接使用 Helm 时，请在启用分享链接之前将
  `instance.config.infrastructure.http.trustedProxies` 设置为入口控制器的 CIDR 范围。未启用分享链接的实例不受影响。
