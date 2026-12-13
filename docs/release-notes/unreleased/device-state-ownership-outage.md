---
section: before-upgrade
---

## en

- **Device ownership.** Updated device-state pods keep ownership changes pending if the database is still unavailable during recovery. They also apply valid changes when the dead letter cannot be saved. During a rolling upgrade, older pods can still consume and acknowledge recovery notices without applying the change. Wait until all device-state pods are updated before relying on this protection.

## es

- **Propiedad de los dispositivos.** Los pods de device-state actualizados mantienen pendientes los cambios de propietario si la base de datos sigue sin estar disponible durante la recuperación. También aplican los cambios válidos cuando no se puede guardar el mensaje en la cola de mensajes fallidos. Durante una actualización gradual, los pods antiguos aún pueden recibir y confirmar los avisos de recuperación sin aplicar el cambio. Espere a que se actualicen todos los pods de device-state antes de confiar en esta protección.

## zh-CN

- **设备所有权。** 如果恢复时数据库仍不可用，更新后的 device-state Pod 会保留待处理的所有权变更。即使无法保存死信，也会应用有效的变更。在滚动升级期间，旧版 Pod 仍可能接收并确认恢复通知，却未应用相应的变更。请等到所有 device-state Pod 更新完毕后再依赖这项保护。
