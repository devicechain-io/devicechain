---
section: before-upgrade
---

## en

- **Command delivery.** Before upgrading, check `defaultCommandTtlSeconds`. Values above `9223372036` now prevent startup because they can cause commands to expire at the wrong time or never expire. Zero still selects the seven-day default. HTTP pulls now return commands already claimed if a database write fails on a later command.

## es

- **Entrega de comandos.** Antes de actualizar, revise `defaultCommandTtlSeconds`. Los valores superiores a `9223372036` ahora impiden el arranque porque pueden hacer que los comandos caduquen en el momento equivocado o que nunca caduquen. El valor cero sigue aplicando el plazo predeterminado de siete días. Si falla una escritura en la base de datos al procesar un comando, las solicitudes de recogida por HTTP ahora devuelven los comandos ya reservados.

## zh-CN

- **命令交付。** 升级前请检查 `defaultCommandTtlSeconds`。超过 `9223372036` 的值可能导致命令在错误的时间过期或永不过期，因此服务现在会拒绝启动。设为零时仍使用默认的七天有效期。通过 HTTP 拉取命令时，如果处理后续命令时写入数据库失败，服务现在会返回已领取的命令。
