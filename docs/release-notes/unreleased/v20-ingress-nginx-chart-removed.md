---
section: before-upgrade
---

## en

- **The chart no longer renders Ingress objects, and `--ingress-controller nginx` is refused.** An instance is served by Traefik and the Gateway API.
  - `ingress.controller` accepts only `gateway`. `ingress.className`, `ingress.annotations`, `ingress.uploadMaxBodySize` and `ingress.legacy` are removed from the chart: a value for them in a run is refused, and one an instance recorded earlier is dropped with a warning.
  - `--ingress-controller nginx` is refused, with nothing changed, and the message names `--ingress-controller gateway`.
  - **Finish the move on v1.18 first.** An instance that still has Ingress objects is refused before anything is applied, with the steps to finish it, unless its Gateway is ready and you pass `--drop-legacy-ingress`. See [Moving an existing install to Traefik](./ingress-cutover.md).
  - A direct Helm install that still sets `ingress.controller=nginx` or one of the removed values fails schema validation.
- **Deprecated, and working exactly as before:** `dcctl upgrade --drop-legacy-ingress`, `dcctl install --remove-legacy-ingress` and `dcctl install --aws-nlb nginx` (and `all`). An install that finished the move on v1.18 can still remove the old controller from v2.0. The three are removed no earlier than a later major release.

## es

- **El chart ya no genera objetos Ingress y `--ingress-controller nginx` se rechaza.** Una instancia se sirve con Traefik y la Gateway API.
  - `ingress.controller` solo acepta `gateway`. `ingress.className`, `ingress.annotations`, `ingress.uploadMaxBodySize` e `ingress.legacy` se eliminan del chart: un valor para ellos en una ejecución se rechaza, y uno que una instancia registró antes se omite con un aviso.
  - `--ingress-controller nginx` se rechaza, sin cambiar nada, y el mensaje nombra `--ingress-controller gateway`.
  - **Termina antes el cambio en v1.18.** Una instancia que aún tiene objetos Ingress se rechaza antes de aplicar nada, con los pasos para terminarlo, salvo que su Gateway esté listo y pases `--drop-legacy-ingress`. Consulta [Mover una instalación existente a Traefik](./ingress-cutover.md).
  - Una instalación directa con Helm que aún define `ingress.controller=nginx` o uno de los valores eliminados falla la validación del esquema.
- **Obsoletos, y funcionando exactamente igual:** `dcctl upgrade --drop-legacy-ingress`, `dcctl install --remove-legacy-ingress` y `dcctl install --aws-nlb nginx` (y `all`). Una instalación que terminó el cambio en v1.18 aún puede eliminar el controlador antiguo desde v2.0. Los tres se eliminarán, como pronto, en una versión mayor posterior.

## zh-CN

- **Chart 不再生成 Ingress 对象，`--ingress-controller nginx` 会被拒绝。** 实例由 Traefik 和 Gateway API 提供服务。
  - `ingress.controller` 只接受 `gateway`。`ingress.className`、`ingress.annotations`、`ingress.uploadMaxBodySize` 和 `ingress.legacy` 已从 Chart 中移除：在某次运行中为它们输入的值会被拒绝，实例之前已记录的值会被丢弃并给出警告。
  - `--ingress-controller nginx` 会被拒绝且不做任何更改，提示信息指向 `--ingress-controller gateway`。
  - **请先在 v1.18 上完成迁移。** 仍有 Ingress 对象的实例会在应用任何内容之前被拒绝，并给出完成迁移的步骤；只有当其 Gateway 已就绪并且你传入 `--drop-legacy-ingress` 时才例外。参见[将现有安装迁移到 Traefik](./ingress-cutover.md)。
  - 直接用 Helm 安装且仍设置 `ingress.controller=nginx` 或任何已移除的值，将无法通过 schema 校验。
- **已弃用，行为与之前完全相同：** `dcctl upgrade --drop-legacy-ingress`、`dcctl install --remove-legacy-ingress` 和 `dcctl install --aws-nlb nginx`（以及 `all`）。在 v1.18 上已完成迁移的安装，仍可在 v2.0 上移除旧控制器。这三项最早在之后的主版本中才会移除。
