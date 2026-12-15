---
section: whats-new
---

## en

- **Connector rollback** returns the connector it updated even if another connector takes its token.

- **Connector renames** now reject a stale request if the original connector has changed tokens. A successful rename returns the connector it updated even if another connector immediately takes the new token.
- **Confirmed LoRaWAN downlinks** keep their `NOT_DELIVERED` outcome when The Things Stack confirms a drop before transmission and publishing the response needs a retry.

## es

- **La reversión de un conector** devuelve el conector actualizado aunque otro conector reutilice su token.

- **El cambio de identificador de un conector** ahora rechaza la solicitud si el conector original ya cambió de identificador. Si el cambio se realiza correctamente, devuelve el conector actualizado aunque otro conector adopte de inmediato el nuevo identificador.
- **Los mensajes descendentes confirmados de LoRaWAN** conservan el resultado `NOT_DELIVERED` cuando The Things Stack confirma que descartó el mensaje antes de transmitirlo y hay que volver a publicar la respuesta.

## zh-CN

- **回滚连接器。** 即使其他连接器复用了原令牌，回滚操作也会返回实际更新的连接器。

- **连接器重命名**时，如果原连接器的标识已变更，系统会拒绝过期的请求。重命名成功后，即使其他连接器立即占用了新标识，系统返回的仍是本次更新的连接器。
- 对于 **LoRaWAN 确认下行消息**，如果 The Things Stack 确认消息在发送前已被丢弃，重试发布响应时会保留 `NOT_DELIVERED` 结果。
