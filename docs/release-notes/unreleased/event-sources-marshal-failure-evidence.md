---
section: whats-new
---

## en

- **An event that cannot be encoded for storage is now recorded on the failed-decode stream.** Before, the rare event that decoded but could not be turned into its stored form was counted and logged, then dropped with nothing to inspect afterwards. It is now recorded on the failed-decode stream of its own tenant, with the decoded event kept for diagnosis and credentials redacted, before its source message is acknowledged. If that stream is unavailable the message is not acknowledged: a captured message is redelivered and an HTTP sender receives a retryable `503` instead of a terminal `500`. The `marshal_failed` drop counter is unchanged.

## es

- **Un evento que no se puede codificar para su almacenamiento ahora se registra en el flujo de fallos de decodificación.** Antes, el raro evento que se decodificaba pero no podía convertirse a su forma almacenada se contaba y se registraba en el log, y luego se descartaba sin dejar nada que inspeccionar. Ahora se registra en el flujo de fallos de decodificación de su propio inquilino, conservando el evento decodificado para el diagnóstico y con las credenciales censuradas, antes de confirmar su mensaje de origen. Si ese flujo no está disponible, el mensaje no se confirma: un mensaje capturado se vuelve a entregar y un emisor HTTP recibe un `503` reintentable en lugar de un `500` terminal. El contador de descartes `marshal_failed` no cambia.

## zh-CN

- **无法编码为存储形式的事件现在会记录到解码失败流。** 此前，极少数已解码但无法转换为存储形式的事件只会被计数并写入日志，随后被丢弃，事后无从查看。现在，该事件会先记录到其所属租户的解码失败流（保留解码后的事件以便诊断，并对凭据做脱敏），然后才确认其源消息。如果该流不可用，则不会确认消息：已捕获的消息会被重新投递，HTTP 发送方会收到可重试的 `503`，而不是终态的 `500`。`marshal_failed` 丢弃计数器保持不变。
