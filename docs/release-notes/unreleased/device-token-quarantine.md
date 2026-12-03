---
section: before-upgrade
---

## en

- **Reusing a deleted device token.** Creating or automatically registering a device with a recently deleted token can return `TOKEN_QUARANTINED`. Retry at the time shown or, with strict MQTT delivery, after queued messages drain and the retention window passes. For routine certificate re-enrollment, reset the certificates on the existing device. Operators with device write access can request an audited early recovery for a deleted token.

## es

- **Reutilización de un token de dispositivo eliminado.** Al crear o registrar automáticamente un dispositivo con un token eliminado recientemente, la operación puede devolver `TOKEN_QUARANTINED`. Vuelva a intentarlo en el momento indicado o, con la entrega MQTT estricta, después de que se vacíe la cola y termine el período de retención. Para volver a inscribir un certificado de forma habitual, restablezca los certificados del dispositivo existente. Los operadores con permiso de escritura de dispositivos pueden solicitar una recuperación anticipada y auditada del token eliminado.

## zh-CN

- **重用已删除的设备令牌。** 使用最近删除的令牌创建或自动注册设备时，可能返回 `TOKEN_QUARANTINED`。请在提示的时间重试。启用严格 MQTT 交付时，请等到排队消息处理完毕且保留期结束后重试。常规证书重新注册应在现有设备上重置证书。拥有设备写入权限的操作员可以申请提前恢复已删除的令牌，申请会记入审计日志。
