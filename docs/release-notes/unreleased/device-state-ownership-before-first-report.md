---
section: whats-new
---

## en

- **Device state.** If a device changes owner before it first reports, device state does not record that change. The device first appears with the owners its first report carries. The next ownership check corrects them, within ten minutes when ownership reconciliation is configured. Earlier releases behave the same way. Previous-release pods that are still running during a rolling upgrade read and write these devices normally.

## es

- **Estado de los dispositivos.** Si un dispositivo cambia de propietario antes de enviar su primer informe, el estado de los dispositivos no registra ese cambio. El dispositivo aparece primero con los propietarios que trae su primer informe. La siguiente comprobación de propiedad los corrige, en un plazo de diez minutos si la reconciliación de propiedad está configurada. Las versiones anteriores se comportan igual. Los pods de la versión anterior que siguen en ejecución durante una actualización gradual leen y escriben estos dispositivos con normalidad.

## zh-CN

- **设备状态。** 如果设备在首次上报之前更换了所有者，设备状态不会记录这次变更。设备首次出现时，所有者以其首次上报所携带的为准。下一次所有权检查会将其更正；如果已配置所有权对账，更正会在十分钟内完成。早期版本的行为与此相同。滚动升级期间仍在运行的上一版本 Pod 可以正常读写这些设备。
