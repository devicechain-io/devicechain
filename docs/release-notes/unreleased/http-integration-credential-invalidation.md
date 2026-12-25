---
section: whats-new
order: 718
---

## en

- **HTTP integration credential rotation.** When a replica learns that a credential has been rejected, only pending device and decoder lookups using that credential return HTTP 503. Retry those requests with the current credential. Uplinks and acknowledgements already using the new credential can finish normally. A request already admitted before an integration is disabled can still finish.

## es

- **Rotación de credenciales de integraciones HTTP.** Cuando una réplica detecta que se ha rechazado una credencial, solo las consultas pendientes de dispositivos y decodificadores que usan esa credencial devuelven HTTP 503. Reintenta esas solicitudes con la credencial vigente. Los mensajes ascendentes y los acuses de recibo que ya usan la nueva credencial pueden completarse con normalidad. Una solicitud ya admitida antes de que se desactive una integración aún puede completarse.

## zh-CN

- **HTTP 集成凭据轮换。** 当副本发现某个凭据被拒绝时，只有使用该凭据且尚未完成的设备和解码器查询会返回 HTTP 503。请使用当前有效的凭据重试这些请求。已使用新凭据的上行消息和下行确认消息仍可正常处理。在集成被停用之前已被接受的请求仍可能完成。
