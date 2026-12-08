---
section: whats-new
---

## en

- **Public dashboard share links (Preview).** A tenant administrator can give anyone a
  read-only link to one published version of a dashboard, showing the device readings of one
  customer the dashboard is already shared with, without signing in. Links are created, listed and
  revoked through the GraphQL API (the console does not show them yet) and opened in a browser
  at `/dash/share.html`; see the public dashboard viewer note. A link shows only latest
  values and bounded history (the last hour, six hours or day) of the devices and measurements
  the version names explicitly, and only from about the moment the customer came to own each
  device: the cutoff is the start of the device's current ownership plus the instance's
  `maxEventFutureSkewSeconds` allowance, so a backlog uploaded after a transfer by a device whose
  clock ran ahead can still appear, and lowering that setting moves the cutoff earlier. A link
  expires after at most seven days (one day by default). It is rejected on the next request after
  it is revoked, after the dashboard is deleted or stops being shared with the customer, and after
  the person who created it loses the required authorities. Versions that use alarms, commands,
  maps, tables, groups, relationships or slots without a fixed device are refused. The GraphQL
  operations are `createDashboardShareLink`, `dashboardShareLinks`, `revokeDashboardShareLink` and
  `revokeDashboardShareLinks`; they require `dashboard:write` and `member:write` held by an
  unscoped member. The credential is returned once and stored only as a keyed digest; viewers
  call `POST /api/dashboard-management/public/graphql` with it as a bearer token. Share links are
  **off by default**; the Before you upgrade section explains how to turn them on.

## es

- **Enlaces públicos de paneles (Preview).** Un administrador del tenant puede dar a cualquiera
  un enlace de solo lectura a una versión publicada de un panel, que muestra las lecturas de los
  dispositivos de un cliente con el que el panel ya está compartido, sin iniciar sesión. Los
  enlaces se crean, listan y revocan mediante la API GraphQL (la consola aún no los muestra) y se
  abren en un navegador en `/dash/share.html`; consulte la nota del visor público de paneles. Un
  enlace muestra solo los últimos valores y un historial acotado (la última hora, seis horas o un
  día) de los dispositivos y medidas que la versión nombra de forma explícita, y solo desde
  aproximadamente el momento en que el cliente pasó a ser propietario de cada dispositivo: el
  límite es el inicio de la propiedad actual del dispositivo más el margen
  `maxEventFutureSkewSeconds` de la instancia, de modo que un historial acumulado que suba tras un
  traspaso un dispositivo con el reloj adelantado aún puede aparecer, y reducir ese ajuste adelanta
  el límite. Un enlace caduca como máximo a los siete días (un día por defecto). Se rechaza en la
  siguiente petición tras revocarlo, tras eliminar el panel o dejar de compartirlo con el cliente,
  y cuando quien lo creó pierde las autoridades necesarias. Se rechazan las versiones que usan
  alarmas, comandos, mapas, tablas, grupos, relaciones o ranuras sin un dispositivo fijo. Las
  operaciones GraphQL son `createDashboardShareLink`, `dashboardShareLinks`,
  `revokeDashboardShareLink` y `revokeDashboardShareLinks`; requieren `dashboard:write` y
  `member:write` en un miembro sin alcance limitado. La credencial se devuelve una sola vez y solo
  se guarda como un resumen con clave; los visitantes llaman a
  `POST /api/dashboard-management/public/graphql` con ella como token bearer. Los enlaces están
  **desactivados por defecto**; la sección Antes de actualizar explica cómo activarlos.

## zh-CN

- **仪表板公开分享链接（Preview）。** 租户管理员可以向任何人提供一个只读链接，无需登录即可
  查看某个仪表板的一个已发布版本，显示该仪表板已共享给的某一个客户的设备读数。链接通过 GraphQL API
  创建、列出和撤销（控制台尚未显示分享链接），并在浏览器中通过 `/dash/share.html` 打开；参见公开仪表板
  查看器的说明。链接只显示该版本明确指定的设备和测量值的最新值及有限历史（最近一小时、六小时或一天），
  并且只显示大约从该客户拥有每台设备之时起的数据：截止点是设备当前所有权的起始时间加上实例的
  `maxEventFutureSkewSeconds` 容许值，因此时钟偏快的设备在转移之后补传的积压数据仍可能出现，调低该设置
  会使截止点提前。链接最长七天后过期（默认一天）。在被撤销、仪表板被删除或不再共享给该客户、以及创建者
  失去所需权限之后，链接会在下一次请求时被拒绝。使用告警、命令、地图、表格、分组、关系或没有固定设备的
  插槽的版本会被拒绝。GraphQL 操作为 `createDashboardShareLink`、`dashboardShareLinks`、
  `revokeDashboardShareLink` 和 `revokeDashboardShareLinks`；需要不受范围限制的成员同时持有
  `dashboard:write` 和 `member:write`。凭据只返回一次，并且只以带密钥的摘要形式存储；查看者以 bearer
  令牌的方式携带它调用 `POST /api/dashboard-management/public/graphql`。分享链接**默认关闭**；如何开启请
  参见“升级前”部分。
