---
section: before-upgrade
---

## en

- **A new device access token must be at least 22 characters.** Creating or updating an `ACCESS_TOKEN` credential, and replacing a device with a supplied token now refuse a `credentialId` shorter than 22 bytes with `INVALID_VALUE`. Importing devices with factory credentials is not affected: those are tokens the devices already carry, so a shorter one is still imported, and a re-run of an earlier import file still reports `EXISTS`. That is 128 bits for a random base64url value; a random UUID, which the console generates, qualifies. Tokens already stored, and short imported ones, keep working, so nothing breaks at upgrade, but each authentication by one shorter than the minimum increments `device_credential_short_access_token_authentications_total` and logs a warning naming the tenant and credential. Before upgrading, check any provisioning scripts that set short access tokens; after upgrading, rotate any credential the metric or the warning points to.

## es

- **Un nuevo token de acceso de dispositivo debe tener al menos 22 caracteres.** Crear o actualizar una credencial `ACCESS_TOKEN`, y reemplazar un dispositivo con un token proporcionado ahora rechazan un `credentialId` de menos de 22 bytes con `INVALID_VALUE`. La importación de dispositivos con credenciales de fábrica no se ve afectada: son tokens que los dispositivos ya llevan, así que uno más corto se sigue importando, y volver a ejecutar un archivo de importación anterior sigue informando `EXISTS`. Eso equivale a 128 bits para un valor base64url aleatorio; un UUID aleatorio, como el que genera la consola, cumple el requisito. Los tokens ya almacenados, y los cortos importados, siguen funcionando, por lo que nada se rompe al actualizar, pero cada autenticación con uno más corto que el mínimo incrementa `device_credential_short_access_token_authentications_total` y registra una advertencia con el tenant y la credencial. Antes de actualizar, revise los scripts de aprovisionamiento que asignen tokens de acceso cortos; después, rote cualquier credencial que señalen la métrica o la advertencia.

## zh-CN

- **新的设备访问令牌至少需要 22 个字符。** 创建或更新 `ACCESS_TOKEN` 凭据以及使用指定令牌替换设备时，短于 22 字节的 `credentialId` 现在会以 `INVALID_VALUE` 被拒绝。使用出厂凭据导入设备不受影响：这些是设备已经携带的令牌，因此较短的令牌仍会被导入，重新运行之前的导入文件仍会报告 `EXISTS`。对于随机的 base64url 值，这相当于 128 位；控制台生成的随机 UUID 满足要求。已存储的令牌以及导入的短令牌继续有效，因此升级不会造成中断，但每次使用短于最小长度的令牌进行认证时，都会使 `device_credential_short_access_token_authentications_total` 递增，并记录一条标明租户和凭据的警告。升级前，请检查设置短访问令牌的预配脚本；升级后，请轮换该指标或警告所指出的凭据。
