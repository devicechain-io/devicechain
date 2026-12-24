---
section: whats-new
---

## en

- **Tenant names in more `dcctl` commands.** `--tenant "Acme Manufacturing"` now works in `attr`, `events` (including replay), `presence`, `product`, `relationship`, `rule test` and device token recovery, as it already did for bulk changes, intents and device credentials. An exact tenant ID still wins, and a command that changes state without a terminal requires the ID.

## es

- **Nombres de inquilino en más comandos de `dcctl`.** `--tenant "Acme Manufacturing"` ahora funciona en `attr`, `events` (incluida la repetición), `presence`, `product`, `relationship`, `rule test` y la recuperación de tokens de dispositivo, igual que ya ocurría con los cambios masivos, las intenciones y las credenciales de dispositivo. Un ID exacto sigue teniendo prioridad, y un comando que cambia el estado sin terminal exige el ID.

## zh-CN

- **更多 `dcctl` 命令支持租户名称。** `--tenant "Acme Manufacturing"` 现在可用于 `attr`、`events`（含重放）、`presence`、`product`、`relationship`、`rule test` 和设备令牌恢复，批量变更、意图和设备凭据此前已支持。精确匹配的租户 ID 仍然优先，在没有终端时更改状态的命令要求提供 ID。
