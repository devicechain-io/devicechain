---
section: whats-new
---

## en

- Opt-in public dashboard links can serve a pinned dashboard, the latest eligible readings, and up to 24 hours of history. Readings are included only when DeviceChain can verify that the approved device belonged to the customer at the reading's timestamp. Share links are disabled by default. Enable them after all four services have upgraded and use the same tenant list on user-management, dashboard-management, device-management, and event-management. Set `DC_DASHBOARD_SHARE_LINK_EVENT_URL` on dashboard-management to the internal listener, for example `http://event-management:8082/internal/share-measurements`. If viewers connect through a trusted ingress proxy, configure its CIDRs in `infrastructure.http.trustedProxies` so viewers receive separate request budgets.

## es

- Los enlaces públicos opcionales de paneles pueden mostrar una versión fija del panel, las últimas lecturas permitidas y hasta 24 horas de historial. Solo se incluyen las lecturas para las que DeviceChain puede verificar que el dispositivo autorizado pertenecía al cliente en el momento de la medición. Los enlaces están desactivados de forma predeterminada. Habilítelos después de actualizar los cuatro servicios y use la misma lista de tenants en user-management, dashboard-management, device-management y event-management. Configure `DC_DASHBOARD_SHARE_LINK_EVENT_URL` en dashboard-management con la dirección del servicio interno, por ejemplo `http://event-management:8082/internal/share-measurements`. Si los usuarios acceden a través de un proxy de entrada de confianza, configure sus CIDR en `infrastructure.http.trustedProxies` para aplicar límites de solicitudes por cliente.

## zh-CN

- 启用公开仪表板链接后，可以查看固定版本的仪表板、符合条件的最新读数以及最长 24 小时的历史数据。只有当 DeviceChain 能够验证获准设备在采集读数时属于指定客户，才会显示该读数。公开链接默认关闭。请在四个服务全部升级后再启用，并在 user-management、dashboard-management、device-management 和 event-management 中使用同一份租户列表。将 dashboard-management 的 `DC_DASHBOARD_SHARE_LINK_EVENT_URL` 指向内部监听地址，例如 `http://event-management:8082/internal/share-measurements`。如果查看者通过受信任的入口代理访问，请在 `infrastructure.http.trustedProxies` 中配置该代理的 CIDR，以便按客户端应用请求限额。
