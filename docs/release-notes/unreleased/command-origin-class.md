---
section: whats-new
---

## en

- **Commands and command batches record how they arrived (preview).** A new `originClass` field on
  `Command` and `CommandBatch` says how the platform classified the arrival: `MANUAL` for a person
  acting under their own sign-in, `SCHEDULE` for a rule reacting to a detection or a campaign
  firing on its schedule, and `OPTIMIZATION` for an agent, an approved agent proposal, a service
  account, or anything that cannot be shown to be one of those. It is derived from the token the
  platform verified, and no caller can set it. It is recorded only: nothing in this release acts on
  it. Commands and batches created before the upgrade, or by a server of the previous release while
  the upgrade rolls out, show `null`. The field is a preview and may change in a minor release.

## es

- **Los comandos y los lotes de comandos registran cómo llegaron (vista previa).** Un nuevo campo
  `originClass` en `Command` y `CommandBatch` indica cómo clasificó la plataforma su llegada:
  `MANUAL` para una persona que actúa con su propio inicio de sesión, `SCHEDULE` para una regla que
  reacciona a una detección o una campaña que se dispara según su programación, y `OPTIMIZATION`
  para un agente, una propuesta de agente aprobada, una cuenta de servicio o cualquier origen que no
  pueda demostrarse que sea uno de los anteriores. Se deriva del token que la plataforma verificó y
  ningún llamador puede establecerlo. Solo se registra: nada en esta versión actúa en función de él.
  Los comandos y lotes creados antes de la actualización, o por un servidor de la versión anterior
  mientras se despliega la actualización, muestran `null`. El campo es una vista previa y puede
  cambiar en una versión menor.

## zh-CN

- **命令和命令批次会记录其到达方式（预览）。** `Command` 和 `CommandBatch` 新增 `originClass`
  字段，说明平台如何对其到达方式进行分类：`MANUAL` 表示某人使用自己的登录身份操作，`SCHEDULE`
  表示规则对检测结果作出响应或活动按计划触发，`OPTIMIZATION` 表示智能体、已批准的智能体提案、服务
  账户，或任何无法证明属于上述类别的来源。该值由平台验证过的令牌推导得出，任何调用方都无法设置。
  它仅作记录：本版本中没有任何功能依据它采取行动。升级前创建的命令和批次，或在升级滚动期间由上一
  版本的服务器创建的命令和批次，显示为 `null`。该字段为预览功能，可能在次要版本中发生变化。
