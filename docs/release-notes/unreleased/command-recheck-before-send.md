---
section: whats-new
---

## en

- **A command is checked again at the moment it is sent.** A command that expired, or whose device was disabled, while the platform waited for a database lock is no longer sent. The check a transport makes just before it acts now covers expiry and a disabled device too: an expired command ends as `EXPIRED`, and a disabled device's command is `HELD` until the device is enabled.

## es

- **Un comando se comprueba de nuevo en el momento de enviarlo.** Ya no se envía un comando que caducó, o cuyo dispositivo se deshabilitó, mientras la plataforma esperaba un bloqueo de la base de datos. La comprobación que un transporte hace justo antes de actuar ahora incluye también la caducidad y el dispositivo deshabilitado: un comando caducado termina como `EXPIRED`, y el de un dispositivo deshabilitado queda en `HELD` hasta que se habilite el dispositivo.

## zh-CN

- **命令在发送的那一刻会再次检查。** 如果平台等待数据库锁期间命令已过期，或其设备已被停用，该命令不再发送。传输层在执行前所做的检查现在也包括过期和设备停用：过期的命令以 `EXPIRED` 结束，已停用设备的命令保持 `HELD`，直到设备重新启用。
