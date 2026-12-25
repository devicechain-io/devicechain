---
section: whats-new
order: 740
---

## en

- **Concurrent device changes answer `STALE_WRITE`.** Creating, editing, moving or deleting credentials, provisioning resets, profile deletions, gateway assignment, device and device type changes and delegated alarm decisions now retry briefly when another write holds the same rows. If the conflict lasts, they answer `STALE_WRITE` and nothing was written: reload and repeat the call.
  - Registration with a provisioning key and secret over HTTPS answers `503 PROVISIONING_UNAVAILABLE` with `Retry-After: 1` when the device stays busy. Certificate registration over MQTT gets the usual connection refusal. The device can connect again.
  - A device import that stops reports how many devices it created. A repeat reports those rows as `EXISTS`.

## es

- **Los cambios simultáneos de dispositivos responden `STALE_WRITE`.** La creación, edición, traslado o eliminación de credenciales, el restablecimiento del aprovisionamiento, la eliminación de perfiles, la asignación de una puerta de enlace, los cambios de dispositivos y de tipos de dispositivo y las decisiones sobre alarmas delegadas se reintentan ahora durante un breve periodo cuando otra escritura ocupa las mismas filas. Si el conflicto continúa, responden `STALE_WRITE` y no se ha escrito nada: vuelve a leer los datos y repite la llamada.
  - El registro por HTTPS con clave y secreto de aprovisionamiento responde `503 PROVISIONING_UNAVAILABLE` con `Retry-After: 1` si el dispositivo sigue ocupado. El registro por certificado a través de MQTT recibe el rechazo de conexión habitual. El dispositivo puede volver a conectarse.
  - Una importación de dispositivos que se detiene indica cuántos dispositivos ha creado. Al repetirla, esas filas aparecen como `EXISTS`.

## zh-CN

- **并发的设备更改会返回 `STALE_WRITE`。** 创建、编辑、迁移或删除凭据，重置预配，删除配置文件，分配网关，更改设备和设备类型，以及处理委托的告警审批时，如果另一写入正占用相同的行，这些操作现在会在短时间内重试。如果冲突持续，则返回 `STALE_WRITE`，且未写入任何数据：请重新读取后再次调用。
  - 设备持续繁忙时，使用预配密钥和密钥口令的 HTTPS 注册会返回 `503 PROVISIONING_UNAVAILABLE` 和 `Retry-After: 1`。通过 MQTT 进行的证书注册会像往常一样被拒绝连接。设备可以重新连接。
  - 中途停止的设备导入会说明已创建多少台设备。重新导入时，这些行会显示为 `EXISTS`。
