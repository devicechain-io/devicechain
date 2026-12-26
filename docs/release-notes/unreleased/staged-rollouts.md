---
section: whats-new
---

## en

- **Staged firmware rollouts need no operator switch.** A rollout can update canary devices first, then growing shares of the devices, with an approval between the cohorts and a pause when the failure rate gets too high. A cohort in `createUpdateRollout` can now name a canary group with `groupToken` instead of listing its devices. The instance setting `infrastructure.updateManagement.rolloutSafety` has no effect, is deprecated, and is still accepted. While an upgrade from an earlier version is in progress, wait until it has finished before you create a staged rollout. See [In stages](../concepts/over-the-air-updates.md#stages).

## es

- **Los despliegues de firmware por etapas ya no necesitan que un operador los active.** Un despliegue puede actualizar primero los dispositivos canario y después partes cada vez mayores de los dispositivos, con una aprobación entre cohortes y una pausa cuando la tasa de fallos es demasiado alta. Una cohorte de `createUpdateRollout` ya puede indicar un grupo canario con `groupToken` en lugar de enumerar sus dispositivos. El ajuste de instancia `infrastructure.updateManagement.rolloutSafety` no tiene efecto, queda obsoleto y se sigue aceptando. Mientras se actualiza desde una versión anterior, espera a que termine antes de crear un despliegue por etapas. Consulta [Por etapas](../concepts/over-the-air-updates.md#stages).

## zh-CN

- **分阶段推出固件不再需要运维人员启用。** 发布可以先更新金丝雀设备，再逐步扩大设备比例，批次之间可要求批准，并可在失败率过高时暂停。`createUpdateRollout` 中的批次现在可以用 `groupToken` 指定一个金丝雀组，而不必列出其中的设备。实例设置 `infrastructure.updateManagement.rolloutSafety` 不再起作用，已弃用，但仍会被接受。从早期版本升级时，请等升级完成后再创建分阶段推出。参见[分阶段](../concepts/over-the-air-updates.md#stages)。
