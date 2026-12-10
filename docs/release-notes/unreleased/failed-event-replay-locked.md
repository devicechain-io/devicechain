---
section: whats-new
---

## en

- **Failed-event replay is still locked off in this release.** The release publishes the replay manifest artifacts that a later release will use to activate replay, but publishing them does not turn replay on. Replay stays unavailable: `dcctl` and the chart refuse to enable it, the services ignore the `infrastructure.messaging.failedEventReplay` setting of the instance configuration (a value of `true` is refused at install and upgrade, and the chart value `failedEventReplayEnabled` is reserved and must stay `false`), and the GraphQL replay requests are refused. Leave both settings off or unset; no action is needed. Failed-event provenance (`dcctl events failed --provenance`) is unaffected.

## es

- **La reproducción de eventos fallidos sigue bloqueada en esta versión.** La versión publica los artefactos del manifiesto de reproducción que usará una versión posterior para activarla, pero publicarlos no activa la reproducción. Sigue sin estar disponible: `dcctl` y el chart se niegan a habilitarla, los servicios ignoran el ajuste `infrastructure.messaging.failedEventReplay` de la configuración de la instancia (un valor `true` se rechaza en la instalación y en la actualización, y el valor del chart `failedEventReplayEnabled` está reservado y debe seguir en `false`), y las solicitudes GraphQL de reproducción se rechazan. Deje ambos ajustes desactivados o sin definir; no hace falta ninguna acción. La procedencia de los eventos fallidos (`dcctl events failed --provenance`) no se ve afectada.

## zh-CN

- **本版本中失败事件重放仍处于锁定状态。** 本版本会发布后续版本用于激活重放的重放清单制品，但发布这些制品并不会开启重放。重放仍不可用：`dcctl` 和 Chart 拒绝启用它，服务会忽略实例配置中的 `infrastructure.messaging.failedEventReplay` 设置（值为 `true` 时安装和升级会被拒绝，Chart 值 `failedEventReplayEnabled` 为保留项，必须保持 `false`），GraphQL 重放请求也会被拒绝。请让这两项设置保持关闭或不设置；无需任何操作。失败事件的来源信息（`dcctl events failed --provenance`）不受影响。
