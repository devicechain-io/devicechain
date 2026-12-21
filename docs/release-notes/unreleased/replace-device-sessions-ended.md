---
section: whats-new
---

## en

- **A replacement keeps its new credential when the old unit cannot be disconnected.** `replaceDevice` used to fail with an error when the outgoing unit's open connection could not be confirmed closed, although the replacement had been saved, so the one-time credential for the new unit was lost. It now returns the result with the new field `sessionsEnded: false`, and the console shows the credential with a warning. The connection closes no later than when its session token expires.

## es

- **Una sustitución conserva su credencial nueva cuando no se puede desconectar la unidad anterior.** `replaceDevice` fallaba con un error cuando no se podía confirmar el cierre de la conexión abierta de la unidad retirada, aunque la sustitución ya se había guardado, de modo que se perdía la credencial de un solo uso de la unidad nueva. Ahora devuelve el resultado con el nuevo campo `sessionsEnded: false`, y la consola muestra la credencial con un aviso. La conexión se cierra como muy tarde cuando caduca su token de sesión.

## zh-CN

- **无法断开旧设备时，更换仍保留新凭据。** 以前，当无法确认被换下设备的已打开连接已关闭时，`replaceDevice` 会返回错误，尽管更换已经保存，新设备的一次性凭据因此丢失。现在它会返回结果，并带有新字段 `sessionsEnded: false`，控制台会显示该凭据并给出警告。该连接最迟在其会话令牌过期时关闭。
