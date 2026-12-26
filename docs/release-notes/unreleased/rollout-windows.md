---
section: whats-new
---

## en

- **A start time for a firmware rollout.** Set `startAt` in `createUpdateRollout` and start the rollout as usual: it tells no device to update before that time, and `waitingUntil` says what it waits for. While an upgrade from an earlier version is in progress, wait until it has finished before you create such a rollout. See [A start time](../concepts/over-the-air-updates.md#rollout-windows).

## es

- **Una hora de inicio para un despliegue de firmware.** Define `startAt` en `createUpdateRollout` e inicia el despliegue como siempre: no ordena actualizar a ningún dispositivo antes de esa hora, y `waitingUntil` dice hasta cuándo espera. Mientras se actualiza desde una versión anterior, espera a que termine antes de crear un despliegue así. Consulta [Una hora de inicio](../concepts/over-the-air-updates.md#rollout-windows).

## zh-CN

- **固件发布的开始时间。**在 `createUpdateRollout` 中设置 `startAt`，然后照常启动发布：在该时间之前不会通知任何设备更新，`waitingUntil` 给出等到何时。从早期版本升级时，请等升级完成后再创建这样的发布。参见[开始时间](../concepts/over-the-air-updates.md#rollout-windows)。
