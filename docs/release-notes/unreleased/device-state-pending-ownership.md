---
section: before-upgrade
---

## en

- **Ownership of devices that have not reported yet.** An ownership change that reaches the live device state before a device's first report is now kept apart from the live state until that report arrives, so the previous release's pods keep processing first reports normally while the upgrade rolls. If a previous-release pod handles the ownership change or the device's first report during the upgrade, the device shows the owners its report carried, which can be its former owner, until the next periodic reconciliation applies the newer ownership (every ten minutes). That reconciliation runs only when `infrastructure.serviceAuth.secret` is set, which `dcctl` does for you. If you install the chart yourself, check that it is set before you upgrade: without it, device-state logs `Orphan sweep disabled` and such a device can keep the earlier owners until it reports again.

## es

- **Propiedad de dispositivos que aún no han enviado datos.** Un cambio de propietario que llega al estado en vivo antes del primer informe de un dispositivo se guarda ahora aparte del estado en vivo hasta que llega ese informe, de modo que los pods de la versión anterior siguen procesando los primeros informes con normalidad mientras avanza la actualización. Si un pod de la versión anterior procesa el cambio de propietario o el primer informe del dispositivo durante la actualización, el dispositivo muestra los propietarios que traía su informe, que pueden ser los anteriores, hasta que la siguiente reconciliación periódica (cada diez minutos) aplica la propiedad más reciente. Esa reconciliación solo se ejecuta si `infrastructure.serviceAuth.secret` está definido, algo que `dcctl` hace por usted. Si instala el chart por su cuenta, compruebe que esté definido antes de actualizar: sin él, device-state registra `Orphan sweep disabled` y ese dispositivo puede conservar los propietarios anteriores hasta que vuelva a enviar datos.

## zh-CN

- **尚未上报的设备的所有权。** 在设备首次上报之前到达实时设备状态的所有权变更，现在会与实时状态分开保存，直到该上报到达，因此在滚动升级期间，上一版本的 Pod 仍能正常处理首次上报。如果升级期间由上一版本的 Pod 处理了该所有权变更或设备的首次上报，该设备会先显示其上报中携带的所有者（可能是之前的所有者），直到下一次周期性对账（每十分钟一次）应用较新的所有权。只有设置了 `infrastructure.serviceAuth.secret` 时才会运行该对账，`dcctl` 会自动设置它。如果您自行安装 chart，请在升级前确认已设置该值：未设置时，device-state 会记录 `Orphan sweep disabled`，此类设备可能会一直保留之前的所有者，直到再次上报。
