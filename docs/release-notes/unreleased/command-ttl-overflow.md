---
section: before-upgrade
---

## en

- **Command delivery.** Before upgrading, check `defaultCommandTtlSeconds`. Values above `9223372036` now prevent startup because they can cause commands to expire at the wrong time or never expire. Zero still selects the seven-day default.

## es

- **Entrega de comandos.** Antes de actualizar, revise `defaultCommandTtlSeconds`. Los valores superiores a `9223372036` ahora impiden el arranque porque pueden hacer que los comandos caduquen en el momento equivocado o que nunca caduquen. El valor cero sigue aplicando el plazo predeterminado de siete días.

## zh-CN

- **命令交付。** 升级前请检查 `defaultCommandTtlSeconds`。超过 `9223372036` 的值可能导致命令在错误的时间过期或永不过期，因此服务现在会拒绝启动。设为零时仍使用默认的七天有效期。
