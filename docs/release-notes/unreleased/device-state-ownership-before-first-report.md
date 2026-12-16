---
section: whats-new
---

## en

- **Device state.** If a device changes owner before it first reports, device state does not record that change. The device first appears with the owners its first report carries. Until the next ownership check corrects them, those owners, even a former owner, can see the device's state, readings and location. The check runs every ten minutes when ownership reconciliation is configured, and a concurrent change or a failed lookup can defer the correction to a later pass. Earlier releases behave the same way. Previous-release pods that are still running during a rolling upgrade read and write these devices normally.

## es

- **Estado de los dispositivos.** Si un dispositivo cambia de propietario antes de enviar su primer informe, el estado de los dispositivos no registra ese cambio. El dispositivo aparece primero con los propietarios que trae su primer informe. Hasta que la siguiente comprobación de propiedad los corrija, esos propietarios, incluso uno anterior, pueden ver el estado, las lecturas y la ubicación del dispositivo. La comprobación se ejecuta cada diez minutos si la conciliación de propiedad está configurada, y un cambio simultáneo o una consulta fallida pueden aplazar la corrección a una pasada posterior. Las versiones anteriores se comportan igual. Los pods de la versión anterior que siguen en ejecución durante una actualización gradual leen y escriben estos dispositivos con normalidad.

## zh-CN

- **设备状态。** 如果设备在首次上报之前更换了所有者，设备状态不会记录这次变更。设备首次出现时，所有者以其首次上报所携带的为准。在下一次所有权检查将其更正之前，这些所有者（即使是原所有者）都可以看到设备的状态、读数和位置。如果已配置所有权对账，该检查每十分钟运行一次；并发变更或查询失败可能使更正推迟到之后的某一轮。早期版本的行为与此相同。滚动升级期间仍在运行的上一版本 Pod 可以正常读写这些设备。
