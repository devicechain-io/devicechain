---
section: before-upgrade
---

## en

- **Devices that pull commands over HTTP must act only after an accepted acknowledgement.** The device already had to acknowledge a command before acting on it. It must now also wait for the `204` answer. On `409` or `404`, it must discard the command. On any other answer, or none, it must send the acknowledgement again before acting. Check device firmware that acts without reading the answer. The C# SDK already throws on any answer other than `204`. See [HTTP command pull](../concepts/commands.md#http-command-pull).

## es

- **Los dispositivos que consultan comandos por HTTP deben actuar solo después de que se acepte su acuse.** El dispositivo ya debía acusar recibo de un comando antes de actuar. Ahora también debe esperar la respuesta `204`. Ante un `409` o un `404`, debe descartar el comando. Ante cualquier otra respuesta, o ninguna, debe volver a enviar el acuse antes de actuar. Revisa el firmware que actúa sin leer la respuesta. El SDK de C# ya lanza una excepción ante cualquier respuesta distinta de `204`. Consulta [Consulta de comandos por HTTP](../concepts/commands.md#http-command-pull).

## zh-CN

- **通过 HTTP 拉取命令的设备必须仅在确认被接受后才执行命令。** 设备原本就必须在执行命令之前先确认，现在还必须等待 `204` 应答。收到 `409` 或 `404` 时，必须丢弃该命令。收到任何其他应答或没有应答时，必须在执行之前重新发送确认。请检查不读取应答就执行命令的设备固件。C# SDK 对除 `204` 之外的任何应答都已会引发异常。参见 [HTTP 命令拉取](../concepts/commands.md#http-command-pull)。
