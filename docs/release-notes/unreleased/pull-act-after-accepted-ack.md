---
section: before-upgrade
order: 54
---

## en

- **Devices that pull commands over HTTP must act only after an accepted acknowledgement.** The device already had to acknowledge a command before acting on it. It must now also wait for the `204` answer. On a timeout, `429` or a `5xx`, it must send the acknowledgement again. On `401`, it must refresh the credential first. On `403`, `404` or `409`, it must stop and discard the command. Check device firmware that acts without reading the answer. The C# SDK already throws on any answer other than `204`. See [HTTP command pull](../concepts/commands.md#http-command-pull).

## es

- **Los dispositivos que consultan comandos por HTTP deben actuar solo después de que se acepte su acuse.** El dispositivo ya debía acusar recibo de un comando antes de actuar. Ahora también debe esperar la respuesta `204`. Si se agota el tiempo de espera, o ante un `429` o un `5xx`, debe volver a enviar el acuse. Ante un `401`, debe renovar antes la credencial. Ante un `403`, un `404` o un `409`, debe detenerse y descartar el comando. Revisa el firmware que actúa sin leer la respuesta. El SDK de C# ya lanza una excepción ante cualquier respuesta distinta de `204`. Consulta [Consulta de comandos por HTTP](../concepts/commands.md#http-command-pull).

## zh-CN

- **通过 HTTP 拉取命令的设备必须仅在确认被接受后才执行命令。** 设备原本就必须在执行命令之前先确认，现在还必须等待 `204` 应答。请求超时，或收到 `429` 或 `5xx` 时，必须重新发送确认。收到 `401` 时，必须先更新凭据。收到 `403`、`404` 或 `409` 时，必须停止并丢弃该命令。请检查不读取应答就执行命令的设备固件。C# SDK 本来就会对除 `204` 之外的任何应答引发异常。参见 [HTTP 命令拉取](../concepts/commands.md#http-command-pull)。
