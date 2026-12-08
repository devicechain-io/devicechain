---
section: before-upgrade
---

## en

- **device-management and event-management now always listen on TCP 8082.** The port serves dashboard share links and is opened whenever those services are deployed, whether share links are on or off. Their Services gain a matching `internal-share` port. With `networkPolicy.enabled`, the chart admits it only from pods in the instance namespace, but an `extraPorts` entry for TCP 8082 would open it to every source, so check for one. If you run your own network policies, a service mesh or a port inventory, allow dashboard-management to reach 8082 on both services before you enable share links; a policy that blocks it makes share links fail.

## es

- **device-management y event-management ahora escuchan siempre en el puerto TCP 8082.** El puerto atiende los enlaces compartidos de paneles y se abre siempre que esos servicios están desplegados, con los enlaces compartidos activados o no. Sus Services incorporan un puerto `internal-share` equivalente. Con `networkPolicy.enabled`, el chart solo lo admite desde pods del namespace de la instancia, pero una entrada de `extraPorts` para el puerto TCP 8082 lo abriría a cualquier origen, así que compruebe si existe. Si usa sus propias políticas de red, una malla de servicios o un inventario de puertos, permita que dashboard-management llegue al puerto 8082 de ambos servicios antes de activar los enlaces compartidos; una política que lo bloquee hace fallar los enlaces compartidos.

## zh-CN

- **device-management 和 event-management 现在始终监听 TCP 8082 端口。** 该端口用于仪表板分享链接，只要部署了这些服务就会开放，无论分享链接是否启用。它们的 Service 新增了对应的 `internal-share` 端口。启用 `networkPolicy.enabled` 时，chart 仅允许实例命名空间内的 Pod 访问该端口，但 `extraPorts` 中针对 TCP 8082 的条目会向所有来源开放，请检查是否存在此类条目。如果您使用自己的网络策略、服务网格或端口清单，请在启用分享链接之前，允许 dashboard-management 访问这两个服务的 8082 端口；阻止该访问的策略会导致分享链接失败。
