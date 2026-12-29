---
section: whats-new
order: 93
---

## en

- **Certificate revocation lists can be fetched (Preview).** `setDeviceRevocationListSource` gives a trust anchor an address to fetch its CA's revocation list from, hourly by default. Each list passes the same checks as an uploaded one. An anchor's first source makes it refuse certificates once no current list is held; send `revocationMode: ENTRIES` to admit them instead. See [fetching a CRL](../concepts/device-certificates.md#crl-fetch).

## es

- **Las listas de revocación de certificados se pueden descargar (vista previa).** `setDeviceRevocationListSource` da a un ancla de confianza una dirección de la que descargar la lista de revocación de su CA, cada hora de forma predeterminada. Cada lista pasa las mismas comprobaciones que una subida. El primer origen de un ancla hace que rechace los certificados cuando no tiene ninguna lista vigente; envía `revocationMode: ENTRIES` para admitirlos. Consulta [descargar una CRL](../concepts/device-certificates.md#crl-fetch).

## zh-CN

- **可以自动获取证书吊销列表（预览）。** `setDeviceRevocationListSource` 为信任锚指定一个获取其 CA 吊销列表的地址，默认每小时获取一次。每份列表都接受与上传列表相同的检查。信任锚的第一个来源会使其在没有当前列表时拒绝证书；若要改为放行，请发送 `revocationMode: ENTRIES`。参见[获取 CRL](../concepts/device-certificates.md#crl-fetch)。
