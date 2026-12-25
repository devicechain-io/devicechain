---
section: before-upgrade
order: 58
---

## en

- **Before every later upgrade, return tenants that enforce control holds to `SHADOW`.** This does not concern the move from v1.18, where no tenant can enforce. It applies once you use [enforcement](../guides/enforcing-control-holds.md#upgrade) on v2.0, a release candidate included: return each tenant, wait until the return is `COMPLETE`, upgrade, wait for the rollout to finish, and request enforcement again. A tenant that still enforces when pods of another release start stops with `RECOVERY_REQUIRED`, and no commands are accepted or sent for it until you return it to `SHADOW`.

## es

- **Antes de cada actualización posterior, devuelve a `SHADOW` los inquilinos que aplican las retenciones de control.** Esto no afecta al paso desde v1.18, donde ningún inquilino puede aplicarlas. Se aplica cuando uses la [aplicación de retenciones](../guides/enforcing-control-holds.md#upgrade) en v2.0, incluidas las versiones candidatas: devuelve cada inquilino, espera a que el retorno esté en `COMPLETE`, actualiza, espera a que termine el despliegue y vuelve a solicitar la aplicación. Si un inquilino todavía aplica las retenciones cuando arrancan pods de otra versión, se detiene con `RECOVERY_REQUIRED` y no se aceptan ni se envían comandos para él hasta que lo devuelvas a `SHADOW`.

## zh-CN

- **今后每次升级之前，请将强制执行控制保持的租户返回 `SHADOW`。** 这与从 v1.18 升级无关，因为在 v1.18 上没有租户可以强制执行。在 v2.0（包括候选版本）上使用[强制执行](../guides/enforcing-control-holds.md#upgrade)之后，则需要这样做：让每个租户返回，等到返回为 `COMPLETE`，再升级，等待滚动更新完成，然后重新请求强制执行。如果另一个版本的 Pod 启动时租户仍在强制执行，该租户会以 `RECOVERY_REQUIRED` 停止；在你让它返回 `SHADOW` 之前，平台既不接受也不发送它的命令。
