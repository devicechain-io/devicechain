---
section: whats-new
order: 90
---

## en

- **A certificate renewal can bring a new key (Preview).** With **Allow a renewal to change the device's key** on a certificate provisioning profile, a device replaces its certificate and its private key in one MQTT connection, with a proof signed by its current key. The old certificate stops working when the new one first connects. Off by default; see [renew with a new key](../guides/device-x509.md#renewal-new-key).

## es

- **Una renovación de certificado puede traer una clave nueva (vista previa).** Con **Permitir que una renovación cambie la clave del dispositivo** en un perfil de aprovisionamiento por certificado, un dispositivo sustituye su certificado y su clave privada en una sola conexión MQTT, con una prueba firmada por su clave actual. El certificado anterior deja de funcionar cuando el nuevo se conecta por primera vez. Desactivado de forma predeterminada; consulta [renovar con una clave nueva](../guides/device-x509.md#renewal-new-key).

## zh-CN

- **证书续期可以更换密钥（预览）。** 在证书预配配置文件中打开**允许续期时更换设备密钥**后，设备可在一次 MQTT 连接中同时更换证书和私钥，并附上由当前密钥签名的证明。新证书首次连接后，旧证书即失效。默认关闭；参见[使用新密钥续期](../guides/device-x509.md#renewal-new-key)。
