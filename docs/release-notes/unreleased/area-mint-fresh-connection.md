---
section: whats-new
---

## en

- **The automation area recovers its service token on its own during a rolling upgrade.** When the area asked a previous-release user-management pod for its service token and was refused, it reused the same connection for every retry, so it could keep reaching that pod, and keep being refused, for as long as the pod ran, even after upgraded pods were serving beside it. Every token request now opens a connection of its own, so a retry can reach an upgraded pod as soon as one is serving.

## es

- **El área de automatización recupera por sí sola su token de servicio durante una actualización progresiva.** Cuando el área pedía su token de servicio a un pod de user-management de la versión anterior y este lo rechazaba, reutilizaba la misma conexión en cada reintento, de modo que podía seguir llegando a ese pod, y seguir recibiendo el rechazo, mientras el pod siguiera en ejecución, incluso cuando ya había pods actualizados atendiendo a su lado. Ahora cada solicitud de token abre su propia conexión, así que un reintento puede llegar a un pod actualizado en cuanto haya uno atendiendo.

## zh-CN

- **在滚动升级期间，自动化区域会自行恢复其服务令牌。** 以前，当该区域向上一版本的 user-management pod 请求服务令牌并被拒绝时，每次重试都会复用同一个连接，因此只要该 pod 仍在运行，它就可能一直连到这个 pod 并一直被拒绝，即使旁边已有升级后的 pod 在提供服务。现在每次令牌请求都会使用独立的连接，因此一旦有升级后的 pod 提供服务，重试即可连到它。
