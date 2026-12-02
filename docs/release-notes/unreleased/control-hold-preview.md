---
section: whats-new
---

## en

- **Control holds (Preview).** device-management now serves the control hold: a person's recorded claim on the control points of a device, or of a published version of a dynamic device group, with a required reason and an expiry of at most seven days. The mutations `placeControlHold`, `renewControlHold` and `releaseControlHold` and the queries `controlClaim` and `controlClaims` all need the new `control:hold` authority. See [control holds](../guides/control-holds.md).
  - **A hold records and refuses nothing in this release.** No attribute write, command, bulk change or schedule is stopped, delayed or cancelled because a hold exists; every claim answers `enforced: false` and no setting turns enforcement on. Do not rely on a hold to protect equipment.
  - Only a person signed in directly places, renews or releases a hold; an agent, a service account and a service are refused. A member limited to a customer or a group acts only on the holds inside that scope. Anyone with `control:hold` who can see a hold may release it, whoever placed it.
  - `control:hold` is not part of any built-in role; `*` satisfies it. Grant it to custom roles only once every user-management pod runs v1.11, and remove the grants before going back to an earlier release: an older pod rejects any edit of a role that contains an authority it does not know.
  - A hold whose expiry has passed is marked `EXPIRED` by a pass that runs every minute (`devicechain_devicemanagement_control_claim_sweep_passes_total`). The hold stopped being live at its expiry; the mark only records it. During the rolling upgrade the same pass restores the resolved membership of a held group version if a pod of the earlier release removed it. `device_control_claims_swept_total{result}` counts what it marked (`expired`) and restored (`membership_restored`).

## es

- **Retenciones de control (vista previa).** device-management ofrece ahora la retención de control: la reclamación registrada de una persona sobre los puntos de control de un dispositivo, o de una versión publicada de un grupo dinámico de dispositivos, con un motivo obligatorio y un vencimiento de siete días como máximo. Las mutaciones `placeControlHold`, `renewControlHold` y `releaseControlHold` y las consultas `controlClaim` y `controlClaims` requieren la nueva autoridad `control:hold`. Consulta [retenciones de control](../guides/control-holds.md).
  - **Una retención registra y no rechaza nada en esta versión.** Ninguna escritura de atributos, comando, cambio masivo ni programación se detiene, se retrasa ni se cancela porque exista una retención; cada reclamación responde `enforced: false` y ningún ajuste activa la aplicación. No confíes en una retención para proteger equipos.
  - Solo una persona que ha iniciado sesión directamente coloca, renueva o libera una retención; un agente, una cuenta de servicio y un servicio se rechazan. Un miembro limitado a un cliente o a un grupo actúa solo sobre las retenciones dentro de ese ámbito. Cualquiera con `control:hold` que pueda ver una retención puede liberarla, la haya colocado quien la haya colocado.
  - `control:hold` no forma parte de ningún rol integrado; `*` la satisface. Concédela a roles personalizados solo cuando todos los pods de user-management ejecuten v1.11, y retira las concesiones antes de volver a una versión anterior: un pod antiguo rechaza cualquier edición de un rol que contenga una autoridad que no conoce.
  - Una retención cuyo vencimiento ha pasado se marca como `EXPIRED` mediante una pasada que se ejecuta cada minuto (`devicechain_devicemanagement_control_claim_sweep_passes_total`). La retención dejó de estar activa en su vencimiento; la marca solo lo registra. Durante la actualización gradual, la misma pasada restaura la pertenencia resuelta de una versión de grupo retenida si un pod de la versión anterior la eliminó. `device_control_claims_swept_total{result}` cuenta lo que marcó (`expired`) y lo que restauró (`membership_restored`).

## zh-CN

- **控制保持（预览）。** device-management 现在提供控制保持：某个人对一台设备、或对动态设备组某个已发布版本的控制点位所做的有记录的声明，必须填写原因，到期时间最长七天。变更 `placeControlHold`、`renewControlHold` 和 `releaseControlHold` 以及查询 `controlClaim` 和 `controlClaims` 都需要新的 `control:hold` 权限。参见[控制保持](../guides/control-holds.md)。
  - **在此版本中，保持只做记录，不拒绝任何操作。** 不会有任何属性写入、命令、批量变更或计划因为存在保持而被阻止、延迟或取消；每条声明都返回 `enforced: false`，没有任何设置可以开启强制执行。不要依赖保持来保护设备。
  - 只有直接登录的人员可以放置、续期或释放保持；代理、服务账号和服务会被拒绝。被限制在某个客户或组的成员只能操作该范围内的保持。任何拥有 `control:hold` 且能看到某个保持的人都可以释放它，无论放置者是谁。
  - `control:hold` 不属于任何内置角色；`*` 满足它。请在所有 user-management Pod 都运行 v1.11 之后再把它授予自定义角色，并在回退到更早版本之前移除这些授权：旧版本的 Pod 会拒绝对包含其未知权限的角色的任何编辑。
  - 到期时间已过的保持会由每分钟运行一次的处理过程标记为 `EXPIRED`（`devicechain_devicemanagement_control_claim_sweep_passes_total`）。保持在到期时即已不再有效；该标记只是把这一点记录下来。在滚动升级期间，如果旧版本的 Pod 移除了某个被保持的组版本的已解析成员关系，同一处理过程会将其恢复。`device_control_claims_swept_total{result}` 统计它标记的（`expired`）和恢复的（`membership_restored`）数量。
