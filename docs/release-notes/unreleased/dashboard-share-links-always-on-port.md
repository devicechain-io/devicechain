---
section: whats-new
---

## en

- **device-management and event-management now always listen on TCP 8082.** The port serves dashboard share links and is open in every install, whether share links are on or off and whether or not `networkPolicy.enabled` is set. Their Services gain a matching `internal-share` port. If you run your own network policies, a service mesh or a port inventory, allow dashboard-management to reach 8082 on both services before you enable share links; a policy that blocks it makes share links fail.

## es

- **device-management y event-management ahora escuchan siempre en el puerto TCP 8082.** El puerto atiende los enlaces compartidos de paneles y está abierto en toda instalación, con los enlaces compartidos activados o no y con `networkPolicy.enabled` o sin él. Sus Services incorporan un puerto `internal-share` equivalente. Si usa sus propias políticas de red, una malla de servicios o un inventario de puertos, permita que dashboard-management llegue al puerto 8082 de ambos servicios antes de activar los enlaces compartidos; una política que lo bloquee hace fallar los enlaces compartidos.

## zh-CN

- **device-management 和 event-management 现在始终监听 TCP 8082 端口。** 该端口用于仪表板分享链接，在每个安装中都开放，无论分享链接是否启用，也无论是否设置了 `networkPolicy.enabled`。它们的 Service 新增了对应的 `internal-share` 端口。如果您使用自己的网络策略、服务网格或端口清单，请在启用分享链接之前，允许 dashboard-management 访问这两个服务的 8082 端口；阻止该访问的策略会导致分享链接失败。
