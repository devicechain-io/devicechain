---
section: whats-new
---

## en

- **A replacement keeps its new credential when the old unit cannot be disconnected.** `replaceDevice` gains the field `sessionsEnded`: when the outgoing unit's open connection cannot be confirmed closed, the result is returned with `sessionsEnded: false` instead of an error, so the one-time credential for the new unit is not lost, and the console shows the credential with a warning. The connection closes no later than when its session token expires. Replacement itself is not available in this release (see the before-upgrade notes), so the field applies once it returns.

## es

- **Una sustitución conserva su credencial nueva cuando no se puede desconectar la unidad anterior.** `replaceDevice` incorpora el campo `sessionsEnded`: cuando no se puede confirmar el cierre de la conexión abierta de la unidad retirada, se devuelve el resultado con `sessionsEnded: false` en lugar de un error, de modo que no se pierde la credencial de un solo uso de la unidad nueva, y la consola muestra la credencial con un aviso. La conexión se cierra como muy tarde cuando caduca su token de sesión. La sustitución en sí no está disponible en esta versión (consulte las notas previas a la actualización), así que el campo se aplica cuando vuelva.

## zh-CN

- **无法断开旧设备时，更换仍保留新凭据。** `replaceDevice` 新增字段 `sessionsEnded`：当无法确认被换下设备的已打开连接已关闭时，会返回结果并带有 `sessionsEnded: false`，而不是返回错误，因此新设备的一次性凭据不会丢失，控制台会显示该凭据并给出警告。该连接最迟在其会话令牌过期时关闭。此版本暂不支持更换操作本身（参见升级前须知），该字段将在更换功能恢复后生效。
