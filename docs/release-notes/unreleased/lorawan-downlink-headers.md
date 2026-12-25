---
section: before-upgrade
---

## en

- **Review LoRaWAN downlink webhooks before upgrading to v2.0.** Check both the draft and the latest published version of each connector. If a name in `headers` or `authHeader` starts with `X-DC-` or matches `Proxy-Authorization` (in any case), remove it. For `authHeader`, use the default `Authorization` or another header your network server accepts. Re-enter the API token, save your changes and publish the connector. Older instances can still send these headers during the upgrade. v2.0 marks affected commands as `UNSENT` and records the reason in the dead-letter list. To review them, add `--kind command --source outbound-connectors` to your `dcctl dead-letters list` command.

## es

- **Revise los webhooks de enlace descendente LoRaWAN antes de actualizar a v2.0.** Compruebe el borrador y la última versión publicada de cada conector. En `headers` y `authHeader`, quite los nombres que empiecen por `X-DC-` o coincidan con `Proxy-Authorization`, sin distinguir entre mayúsculas y minúsculas. En `authHeader`, use la cabecera predeterminada `Authorization` u otra cabecera que acepte su servidor de red. Vuelva a introducir el token de la API, guarde los cambios y publique el conector. Durante la actualización, las instancias anteriores aún pueden enviar estas cabeceras. La versión v2.0 marca los comandos afectados como `UNSENT` y registra el motivo en la lista de mensajes fallidos. Para consultarlos, añada `--kind command --source outbound-connectors` al comando `dcctl dead-letters list`.

## zh-CN

- **升级到 v2.0 前，请检查 LoRaWAN 下行 Webhook。** 检查每个连接器的草稿和最新发布的版本。从 `headers` 和 `authHeader` 中移除所有以 `X-DC-` 开头或名为 `Proxy-Authorization` 的请求头（不区分大小写）。对于 `authHeader`，请使用默认的 `Authorization` 或网络服务器支持的其他请求头。重新输入 API 令牌，保存并发布连接器。升级期间，旧版本的实例仍可能发送这些请求头。v2.0 会将受影响的命令标记为 `UNSENT`，并在死信列表中记录原因。查看时，请在 `dcctl dead-letters list` 命令中添加 `--kind command --source outbound-connectors`。
