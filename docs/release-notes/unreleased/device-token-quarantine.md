---
section: before-upgrade
---

## en

- If you use an external broker, apply the current per-area grants before upgrading device-management. Token quarantine needs permission to read the capture stream retention settings and, with strict MQTT delivery, to confirm that queued messages have drained. Without these permissions, deleted tokens remain quarantined indefinitely.

- Early token recovery requires the deletion generation returned by `deviceTokenQuarantine`. With dcctl, supply it as `--deletion-generation`.

- **Reusing a deleted device token.** Creating or automatically registering a device with a recently deleted token can return `TOKEN_QUARANTINED`. Retry at the time shown or, with strict MQTT delivery, after queued messages drain and the retention window passes. For routine certificate re-enrollment, reset the certificates on the existing device. Operators with device write access can request an audited early recovery for a deleted token.

- After early token recovery, queued telemetry from the deleted device is refused and the replacement can sync its configuration on first connect. A certificate reset preserves token and password credentials and keeps retired certificates blocked when renewal is disabled.

## es

- Si usa un broker externo, aplique los permisos vigentes de cada servicio antes de actualizar device-management. La cuarentena de tokens necesita permiso para consultar la configuración de retención del flujo de captura y, con la entrega MQTT estricta, para confirmar el vaciado de la cola de mensajes. Sin estos permisos, los tokens eliminados permanecen en cuarentena indefinidamente.

- Para recuperar un token antes de tiempo, indique la generación de eliminación devuelta por `deviceTokenQuarantine`. En dcctl, use `--deletion-generation`.

- **Reutilización de un token de dispositivo eliminado.** Al crear o registrar automáticamente un dispositivo con un token eliminado recientemente, la operación puede devolver `TOKEN_QUARANTINED`. Vuelva a intentarlo en el momento indicado o, con la entrega MQTT estricta, después de que se vacíe la cola y termine el período de retención. Para volver a inscribir un certificado de forma habitual, restablezca los certificados del dispositivo existente. Los operadores con permiso de escritura de dispositivos pueden solicitar una recuperación anticipada y auditada del token eliminado.

- Después de una recuperación anticipada del token, se rechaza la telemetría pendiente del dispositivo eliminado y su reemplazo puede sincronizar la configuración en la primera conexión. El restablecimiento de certificados conserva las credenciales de token y contraseña y sigue bloqueando los certificados retirados cuando se desactiva la renovación.

## zh-CN

- 如果使用外部消息代理，请在升级 device-management 前应用各服务的最新服务权限。令牌隔离需要读取捕获流保留设置的权限。启用严格 MQTT 交付时，还需要确认消息队列已清空的权限。缺少这些权限时，已删除的令牌将被无限期隔离。

- 提前恢复令牌时，请提供 `deviceTokenQuarantine` 返回的删除代次。在 dcctl 中使用 `--deletion-generation`。

- **重用已删除的设备令牌。** 使用最近删除的令牌创建或自动注册设备时，可能返回 `TOKEN_QUARANTINED`。请在提示的时间重试。启用严格 MQTT 交付时，请等到排队消息处理完毕且保留期结束后重试。常规证书重新注册应在现有设备上重置证书。拥有设备写入权限的操作员可以申请提前恢复已删除的令牌，申请会记入审计日志。

- 提前恢复令牌后，系统会拒绝已删除设备的排队遥测数据，替换设备可在首次连接时同步配置。重置证书会保留令牌和密码凭据，关闭续订后仍会拒绝已退役的证书。
