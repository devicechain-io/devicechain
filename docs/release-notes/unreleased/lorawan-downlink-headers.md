---
section: before-upgrade
order: 55
---

## en

- **Review LoRaWAN downlink webhooks before you upgrade.** Check both the draft and the latest published version of each connector. Remove any name in `headers` or `authHeader` that starts with `X-DC-` or is `Proxy-Authorization`, in any capitalization. For `authHeader`, use the default `Authorization` or another header your network server accepts. Enter the API token again, save and publish the connector. v2.0 marks affected commands as `UNSENT` and records the reason in the dead letters. To see them, run `dcctl dead-letters list` with `--kind command --source outbound-connectors`.

## es

- **Revisa los webhooks de enlace descendente LoRaWAN antes de actualizar.** Comprueba el borrador y la última versión publicada de cada conector. Quita de `headers` y `authHeader` los nombres que empiecen por `X-DC-` o sean `Proxy-Authorization`, sin distinguir mayúsculas de minúsculas. En `authHeader`, usa la cabecera predeterminada `Authorization` u otra que acepte tu servidor de red. Vuelve a introducir el token de la API, guarda y publica el conector. v2.0 marca los comandos afectados como `UNSENT` y registra el motivo en los mensajes fallidos. Para verlos, ejecuta `dcctl dead-letters list` con `--kind command --source outbound-connectors`.

## zh-CN

- **升级前请检查 LoRaWAN 下行 Webhook。** 检查每个连接器的草稿和最新发布的版本。从 `headers` 和 `authHeader` 中移除所有以 `X-DC-` 开头或名为 `Proxy-Authorization` 的请求头（不区分大小写）。对于 `authHeader`，请使用默认的 `Authorization` 或网络服务器接受的其他请求头。重新输入 API 令牌，保存并发布连接器。v2.0 会将受影响的命令标记为 `UNSENT`，并在死信中记录原因。要查看它们，请运行 `dcctl dead-letters list` 并加上 `--kind command --source outbound-connectors`。
