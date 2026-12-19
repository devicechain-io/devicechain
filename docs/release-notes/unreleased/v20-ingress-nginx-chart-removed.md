---
section: before-upgrade
---

## en

- **The chart no longer renders Ingress objects, and `--ingress-controller nginx` is refused.** An instance is served by Traefik and the Gateway API.
  - `ingress.controller` accepts only `gateway`. `ingress.className`, `ingress.annotations`, `ingress.uploadMaxBodySize` and `ingress.legacy` are removed from the chart: a value for them in a run is refused, and one an instance recorded earlier is dropped with a warning.
  - `--ingress-controller nginx` is refused, with nothing changed, and the message names `--ingress-controller gateway`.
  - **Finish the move on v1.18 first.** An instance that still has Ingress objects is refused before anything is applied, with the steps to finish it, unless its Gateway is ready and you pass `--drop-legacy-ingress`. See [Moving an existing install to Traefik](./ingress-cutover.md).
  - A direct Helm install that still sets `ingress.controller=nginx` or one of the removed values fails schema validation.
  - **Helm will not delete live routes.** While the release still owns Ingress objects, the chart refuses to render unless `ingress.removeLegacyRoutes=true`; `--drop-legacy-ingress` sets it after its checks. `helm template` and client dry runs are unaffected. dcctl decides from the Ingress objects the instance's own release owns, not from their class or namespace.
  - `--drop-legacy-ingress` also refuses when the Gateway names an https Secret that is missing or incomplete, and warns, without refusing, when DNS still resolves to ingress-nginx or cannot be read.
  - A recorded `nginx` front end that no Ingress backs is cleared by the next upgrade, and `--ingress-controller gateway|auto` repairs a recorded value this release does not know. Removed settings still held in the overlay or the Helm revision are dropped with a warning.
  - On a local cluster that runs both controllers, a new instance is reached through a printed `kubectl port-forward` to Traefik, not through ports 80 and 443, which ingress-nginx still holds.
  - **Before a pruning sync (Argo CD with prune, Flux, or any tool that renders without reading the cluster), run `kubectl -n dci-<instance> get ingress` yourself.** A chart cannot refuse what it cannot see: those tools render offline and the chart's guard sees nothing. If an Ingress object is listed, finish the move first. The chart prints this command in its notes. When Helm can read the cluster, an upgrade that has not set `ingress.removeLegacyRoutes` needs permission to `list` Ingress objects in the instance namespace; an install, and an upgrade that sets it, need none.
  - `dcctl` also counts every Ingress object the deployed Helm release names in its manifest, so an edited or missing ownership annotation cannot hide a route from it.
  - The drop needs more than a Ready certificate: the Gateway must be Programmed, every HTTPRoute of the instance Accepted, and the GatewayClass the upgrade will apply (`ingress.gateway.className` from your overlay, else `traefik`) must exist and be accepted. Its DNS check runs under one short deadline and warns on anything it cannot resolve or match; a local cluster is recognised by its API server being on the loopback, not by its context name.
  - `enable_ingress_nginx=true` is refused on a cluster that has no ingress-nginx release: the controller is only kept for an install that already runs it.
  - `dcctl install` passes `enable_ingress_nginx=true` only where its own ingress-nginx release exists. An ingress-nginx you installed yourself is left exactly as it is: the instance is served through the Gateway, and Traefik is reached on its NodePort (a local cluster's host ports 80/443 stay with your controller until you move them; the install report prints the port-forward that works meanwhile). If dcctl cannot tell whether it installed the controller, it stops and names the access to fix.
- **Deprecated, and working exactly as before:** `dcctl upgrade --drop-legacy-ingress`, `dcctl install --remove-legacy-ingress` and `dcctl install --aws-nlb nginx` (and `all`). An install that finished the move on v1.18 can still remove the old controller from v2.0. The three are removed no earlier than a later major release.

## es

- **El chart ya no genera objetos Ingress y `--ingress-controller nginx` se rechaza.** Una instancia se sirve con Traefik y la Gateway API.
  - `ingress.controller` solo acepta `gateway`. `ingress.className`, `ingress.annotations`, `ingress.uploadMaxBodySize` e `ingress.legacy` se eliminan del chart: un valor para ellos en una ejecución se rechaza, y uno que una instancia registró antes se omite con un aviso.
  - `--ingress-controller nginx` se rechaza, sin cambiar nada, y el mensaje nombra `--ingress-controller gateway`.
  - **Termina antes el cambio en v1.18.** Una instancia que aún tiene objetos Ingress se rechaza antes de aplicar nada, con los pasos para terminarlo, salvo que su Gateway esté listo y pases `--drop-legacy-ingress`. Consulta [Mover una instalación existente a Traefik](./ingress-cutover.md).
  - Una instalación directa con Helm que aún define `ingress.controller=nginx` o uno de los valores eliminados falla la validación del esquema.
  - **Helm no eliminará rutas activas.** Mientras la release siga siendo propietaria de objetos Ingress, el chart se niega a generarse salvo que `ingress.removeLegacyRoutes=true`; `--drop-legacy-ingress` lo define tras sus comprobaciones. `helm template` y los dry-run del cliente no se ven afectados. dcctl decide por los objetos Ingress que posee la release de la propia instancia, no por su clase ni su namespace.
  - `--drop-legacy-ingress` también se niega cuando el Gateway nombra un Secret https que falta o está incompleto, y avisa, sin negarse, cuando el DNS aún resuelve a ingress-nginx o no puede leerse.
  - Un front end `nginx` registrado que ningún Ingress respalda se borra en la siguiente actualización, y `--ingress-controller gateway|auto` repara un valor registrado que esta versión no conoce. Los ajustes eliminados que sigan en la superposición o en la revisión de Helm se descartan con un aviso.
  - En un clúster local con ambos controladores, una instancia nueva se alcanza con un `kubectl port-forward` a Traefik que se imprime, no por los puertos 80 y 443, que ingress-nginx aún conserva.
  - **Antes de una sincronización con poda (Argo CD con prune, Flux o cualquier herramienta que renderiza sin leer el clúster), ejecuta tú mismo `kubectl -n dci-<instancia> get ingress`.** Un chart no puede rechazar lo que no ve: esas herramientas renderizan sin conexión y la protección del chart no ve nada. Si aparece un objeto Ingress, termina antes el cambio. El chart imprime este comando en sus notas. Cuando Helm puede leer el clúster, una actualización que no define `ingress.removeLegacyRoutes` necesita permiso para hacer `list` de objetos Ingress en el namespace de la instancia; una instalación, y una actualización que lo define, no necesitan ninguno.
  - `dcctl` también cuenta todo objeto Ingress que la release de Helm desplegada nombra en su manifiesto, de modo que una anotación de propiedad editada o ausente no oculta una ruta.
  - El paso necesita algo más que un certificado listo: el Gateway debe estar Programmed, todo HTTPRoute de la instancia Accepted, y la GatewayClass que aplicará la actualización (`ingress.gateway.className` de tu superposición, si no `traefik`) debe existir y estar aceptada. Su comprobación de DNS corre bajo un plazo corto único y avisa de todo lo que no puede resolver o hacer coincidir; un clúster local se reconoce porque su servidor de API está en loopback, no por el nombre de su contexto.
  - `enable_ingress_nginx=true` se rechaza en un clúster que no tiene release de ingress-nginx: el controlador solo se conserva para una instalación que ya lo ejecuta.
  - `dcctl install` pasa `enable_ingress_nginx=true` solo cuando existe su propio release de ingress-nginx. Un ingress-nginx que instalaste tú se deja exactamente como está: la instancia se sirve a través del Gateway y Traefik se alcanza por su NodePort (en un clúster local los puertos 80/443 del host siguen con tu controlador hasta que los muevas; el informe de la instalación imprime el port-forward que funciona mientras tanto). Si dcctl no puede saber si instaló el controlador, se detiene y nombra el acceso que hay que corregir.
- **Obsoletos, y funcionando exactamente igual:** `dcctl upgrade --drop-legacy-ingress`, `dcctl install --remove-legacy-ingress` y `dcctl install --aws-nlb nginx` (y `all`). Una instalación que terminó el cambio en v1.18 aún puede eliminar el controlador antiguo desde v2.0. Los tres se eliminarán, como pronto, en una versión mayor posterior.

## zh-CN

- **Chart 不再生成 Ingress 对象，`--ingress-controller nginx` 会被拒绝。** 实例由 Traefik 和 Gateway API 提供服务。
  - `ingress.controller` 只接受 `gateway`。`ingress.className`、`ingress.annotations`、`ingress.uploadMaxBodySize` 和 `ingress.legacy` 已从 Chart 中移除：在某次运行中为它们输入的值会被拒绝，实例之前已记录的值会被丢弃并给出警告。
  - `--ingress-controller nginx` 会被拒绝且不做任何更改，提示信息指向 `--ingress-controller gateway`。
  - **请先在 v1.18 上完成迁移。** 仍有 Ingress 对象的实例会在应用任何内容之前被拒绝，并给出完成迁移的步骤；只有当其 Gateway 已就绪并且你传入 `--drop-legacy-ingress` 时才例外。参见[将现有安装迁移到 Traefik](./ingress-cutover.md)。
  - 直接用 Helm 安装且仍设置 `ingress.controller=nginx` 或任何已移除的值，将无法通过 schema 校验。
  - **Helm 不会删除在用的路由。** 只要该 release 仍拥有 Ingress 对象，除非 `ingress.removeLegacyRoutes=true`，Chart 就拒绝渲染；`--drop-legacy-ingress` 会在检查通过后设置它。`helm template` 和客户端 dry-run 不受影响。dcctl 根据实例自己的 release 所拥有的 Ingress 对象来判断，而不是根据它们的类或命名空间。
  - 当 Gateway 指定的 https Secret 缺失或不完整时，`--drop-legacy-ingress` 也会拒绝；当 DNS 仍解析到 ingress-nginx 或无法读取时，它会发出警告但不拒绝。
  - 没有任何 Ingress 支撑的已记录 `nginx` 前端会在下一次升级时被清除，`--ingress-controller gateway|auto` 可以修复本版本不认识的已记录值。覆盖值或 Helm 修订中仍保留的已移除设置会被丢弃并给出警告。
  - 在同时运行两种控制器的本地集群上，新实例通过打印出的、指向 Traefik 的 `kubectl port-forward` 访问，而不是通过仍被 ingress-nginx 占用的 80 和 443 端口。
  - **在执行带清理的同步之前（启用 prune 的 Argo CD、Flux，或任何不读取集群就渲染的工具），请自行运行 `kubectl -n dci-<实例> get ingress`。** Chart 无法拒绝它看不到的东西：这些工具离线渲染，Chart 的保护看不到任何对象。如果列出了 Ingress 对象，请先完成迁移。Chart 会在其说明中打印此命令。当 Helm 能读取集群时，未设置 `ingress.removeLegacyRoutes` 的升级需要有权限在实例命名空间中 `list` Ingress 对象；安装以及设置了它的升级则不需要任何权限。
  - `dcctl` 还会统计已部署的 Helm release 在其清单中列出的每个 Ingress 对象，因此被编辑或缺失的归属注解无法对它隐藏路由。
  - 该步骤需要的不止是就绪的证书：Gateway 必须处于 Programmed，实例的每个 HTTPRoute 都被 Accepted，并且本次升级将应用的 GatewayClass（你的覆盖值中的 `ingress.gateway.className`，否则为 `traefik`）必须存在且被接受。它的 DNS 检查在一个简短的统一期限内运行，对任何无法解析或匹配的内容发出警告；本地集群的判断依据是其 API 服务器位于回环地址，而不是上下文名称。
  - 在没有 ingress-nginx release 的集群上，`enable_ingress_nginx=true` 会被拒绝：该控制器只为已经在运行它的安装保留。
  - `dcctl install` 仅在存在其自身的 ingress-nginx release 时才传入 `enable_ingress_nginx=true`。你自己安装的 ingress-nginx 会保持原样：实例通过 Gateway 提供服务，Traefik 通过其 NodePort 访问（本地集群的主机端口 80/443 在你移走之前仍归你的控制器所有；安装报告会打印期间可用的 port-forward）。如果 dcctl 无法判断该控制器是否由它安装，它会停止并指出需要修复的访问权限。
- **已弃用，行为与之前完全相同：** `dcctl upgrade --drop-legacy-ingress`、`dcctl install --remove-legacy-ingress` 和 `dcctl install --aws-nlb nginx`（以及 `all`）。在 v1.18 上已完成迁移的安装，仍可在 v2.0 上移除旧控制器。这三项最早在之后的主版本中才会移除。
