---
section: before-upgrade
---

## en

- **Ownership of devices that have not reported yet.** An ownership change that reaches the live device state before a device's first report is now kept apart from the live state until that report arrives, so the previous release's pods keep processing first reports normally while the upgrade rolls. If a previous-release pod handles a device's first report during the upgrade, the device shows the owners its report carried until the next periodic reconciliation applies the newer ownership. Nothing needs to be done before or after the upgrade.

## es

- **Propiedad de dispositivos que aún no han enviado datos.** Un cambio de propietario que llega al estado en vivo antes del primer informe de un dispositivo se guarda ahora aparte del estado en vivo hasta que llega ese informe, de modo que los pods de la versión anterior siguen procesando los primeros informes con normalidad mientras avanza la actualización. Si un pod de la versión anterior procesa el primer informe de un dispositivo durante la actualización, el dispositivo muestra los propietarios que traía su informe hasta que la siguiente reconciliación periódica aplica la propiedad más reciente. No hay que hacer nada antes ni después de la actualización.

## zh-CN

- **尚未上报的设备的所有权。** 在设备首次上报之前到达实时设备状态的所有权变更，现在会与实时状态分开保存，直到该上报到达，因此在滚动升级期间，上一版本的 Pod 仍能正常处理首次上报。如果升级期间由上一版本的 Pod 处理了某台设备的首次上报，该设备会先显示其上报中携带的所有者，直到下一次周期性对账应用较新的所有权。升级前后都无需执行任何操作。
