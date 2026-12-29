---
section: whats-new
order: 92
---

## en

- **LwM2M devices can authenticate with a client certificate (Preview).** An entry of the `--lwm2m-identities` file can carry `certificateSha256` in place of a pre-shared key, and the service presents the certificate that `functionalAreas.lwm2m-ingest.serverCertificateSecret` names. The device's certificate must already be registered in DeviceChain; revoking it ends the device's registration at its next Update. Pre-shared keys work as before on the same port. Finish the upgrade to v2.1 first, then add certificate entries in a second `dcctl upgrade`: an LwM2M pod of an earlier version that restarts on a configuration with them does not start. See [LwM2M devices with a client certificate](./edge-services.md#lwm2m-certificates).

## es

- **Los dispositivos LwM2M pueden autenticarse con un certificado de cliente (vista previa).** Una entrada del archivo de `--lwm2m-identities` puede llevar `certificateSha256` en lugar de una clave precompartida, y el servicio presenta el certificado que nombra `functionalAreas.lwm2m-ingest.serverCertificateSecret`. El certificado del dispositivo debe estar ya registrado en DeviceChain; revocarlo termina el registro del dispositivo en su siguiente Update. Las claves precompartidas funcionan como antes en el mismo puerto. Termina primero la actualización a v2.1 y añade después las entradas con certificado en un segundo `dcctl upgrade`: un pod LwM2M de una versión anterior que se reinicie con una configuración que las contenga no arranca. Consulta [Dispositivos LwM2M con certificado de cliente](./edge-services.md#lwm2m-certificates).

## zh-CN

- **LwM2M 设备可以使用客户端证书认证（预览）。** `--lwm2m-identities` 文件的条目可以用 `certificateSha256` 代替预共享密钥，服务会出示 `functionalAreas.lwm2m-ingest.serverCertificateSecret` 所指定的证书。设备证书必须已在 DeviceChain 中注册；撤销后，设备的注册会在下一次 Update 时结束。预共享密钥在同一端口上照常工作。请先完成到 v2.1 的升级，再通过第二次 `dcctl upgrade` 添加证书条目：早期版本的 LwM2M Pod 如果在包含这些条目的配置上重启，将无法启动。参见[使用客户端证书的 LwM2M 设备](./edge-services.md#lwm2m-certificates)。
