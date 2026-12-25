---
section: whats-new
order: 730
---

## en

- **Bulk changes.** A bulk change that expires while its start request is being processed stays unstarted, and the request returns an expiry error. If you use the snapshot Preview, snapshot changes start again about 35 seconds after the upgrade, once every device-management pod has been seen running the same release. Until then a start or resume answers `BULK_CHANGES_NOT_ACTIVATED`: repeat it.

## es

- **Cambios masivos.** Un cambio masivo que caduca mientras se procesa su solicitud de inicio queda sin iniciar, y la solicitud devuelve un error de caducidad. Si usas la versión preliminar con instantáneas, esos cambios vuelven a iniciarse unos 35 segundos después de actualizar, cuando se ha comprobado que todos los pods de device-management ejecutan la misma versión. Hasta entonces, iniciar o reanudar responde `BULK_CHANGES_NOT_ACTIVATED`: repite la solicitud.

## zh-CN

- **批量变更。** 在启动请求处理期间到期的批量变更会保持未启动状态，该请求会返回到期错误。如果你使用基于快照的预览功能，升级后约 35 秒，在确认所有 device-management Pod 都运行同一版本之后，基于快照的变更才能再次启动。在此之前，启动或恢复会返回 `BULK_CHANGES_NOT_ACTIVATED`，请重复该请求。
