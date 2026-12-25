---
section: whats-new
---

## en

- **Staged firmware rollouts from the console.** **New rollout** can now update a canary group first, then growing shares of the devices, with an approval between the stages and a pause when the failure rate gets too high. Staged rollouts no longer need an operator to turn them on: the instance setting `infrastructure.updateManagement.rolloutSafety` has no effect, is deprecated, and is still accepted. While an upgrade from an earlier version is in progress, wait until it has finished before you create a staged rollout.

## es

- **Despliegues de firmware por etapas desde la consola.** **Nuevo despliegue** ya puede actualizar primero un grupo canario y después partes cada vez mayores de los dispositivos, con una aprobación entre etapas y una pausa cuando la tasa de fallos es demasiado alta. Los despliegues por etapas ya no necesitan que un operador los active: el ajuste de instancia `infrastructure.updateManagement.rolloutSafety` no tiene efecto, queda obsoleto y se sigue aceptando. Mientras se actualiza desde una versión anterior, espera a que termine antes de crear un despliegue por etapas.

## zh-CN

- **在控制台中分阶段推出固件。** **新建推出**现在可以先更新一个金丝雀组，再逐步扩大设备比例，阶段之间可要求批准，并可在失败率过高时暂停。分阶段推出不再需要运维人员启用：实例设置 `infrastructure.updateManagement.rolloutSafety` 不再起作用，已弃用，但仍会被接受。从早期版本升级时，请等升级完成后再创建分阶段推出。
