---
section: whats-new
order: 91
---

## en

- **Devices can send events over HTTPS with a client certificate (Preview).** An HTTPS address of its own accepts events from a device that presents its registered certificate, with no token in the body. It is off until `eventSources.deviceHttps.secretName` names a TLS Secret in your values file. The address needs a cluster that gives `LoadBalancer` Services an address: without one, `dcctl upgrade` waits 10 minutes and then fails. A revoked certificate is refused after about 10 seconds. See [sending events over HTTPS](../guides/device-x509.md#https).

## es

- **Los dispositivos pueden enviar eventos por HTTPS con un certificado de cliente (vista previa).** Una dirección HTTPS propia acepta eventos de un dispositivo que presenta su certificado registrado, sin token en el cuerpo. Está desactivada hasta que `eventSources.deviceHttps.secretName` nombra un Secret TLS en tu archivo de valores. La dirección necesita un clúster que asigne direcciones a los Services `LoadBalancer`: sin ellas, `dcctl upgrade` espera 10 minutos y después falla. Un certificado revocado se rechaza al cabo de unos 10 segundos. Consulta [enviar eventos por HTTPS](../guides/device-x509.md#https).

## zh-CN

- **设备可以使用客户端证书通过 HTTPS 发送事件（预览）。** 一个独立的 HTTPS 地址接受出示已注册证书的设备发送的事件，请求体中无需令牌。在 values 文件的 `eventSources.deviceHttps.secretName` 写入 TLS Secret 名称之前，它保持关闭。该地址要求集群能为 `LoadBalancer` Service 分配地址；否则，`dcctl upgrade` 会等待 10 分钟后失败。已撤销的证书会在大约 10 秒后被拒绝。参见[通过 HTTPS 发送事件](../guides/device-x509.md#https)。
