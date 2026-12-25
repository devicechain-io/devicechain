---
section: whats-new
order: 400
---

## en

- **A command is checked again at the moment it is sent.** A command that expired, or whose device was disabled, while the platform waited for a database lock is no longer sent. The check a transport makes just before it acts now covers expiry and a disabled device too. A disabled device's command is `HELD` until the device is enabled. A command refused because it expired usually ends as `EXPIRED`, but it can still end as `TIMEOUT` if the expiry sweep reaches it before the refusal is recorded.

## es

- **Un comando se comprueba de nuevo en el momento de enviarlo.** Ya no se envía un comando que caducó, o cuyo dispositivo se deshabilitó, mientras la plataforma esperaba un bloqueo de la base de datos. La comprobación que un transporte hace justo antes de actuar ahora incluye también la caducidad y el dispositivo deshabilitado. El comando de un dispositivo deshabilitado queda en `HELD` hasta que se habilite el dispositivo. Un comando rechazado porque caducó suele terminar como `EXPIRED`, pero todavía puede terminar como `TIMEOUT` si el barrido de caducidad llega a él antes de que se registre el rechazo.

## zh-CN

- **命令在发送的那一刻会再次检查。** 如果平台等待数据库锁期间命令已过期，或其设备已被停用，该命令不再发送。传输层在执行前所做的检查现在也包括过期和设备停用。已停用设备的命令保持 `HELD`，直到设备重新启用。因过期而被拒绝的命令通常以 `EXPIRED` 结束，但如果过期清扫在拒绝被记录之前先处理了它，仍可能以 `TIMEOUT` 结束。
