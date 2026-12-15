---
section: whats-new
---

## en

- **Integration requests.** Once device management rejects a credential, a pending authentication check can no longer restore it to the cache. If a decoder lookup fails after the cached plan reaches its 15-minute limit, the sender now receives HTTP 503 and can retry.

## es

- **Solicitudes de integración.** Cuando el servicio de gestión de dispositivos rechaza una credencial, una comprobación de autenticación pendiente ya no puede volver a guardarla en caché. Si falla la consulta del decodificador cuando el plan almacenado en caché ya ha alcanzado el límite de 15 minutos, el remitente recibe HTTP 503 y puede volver a intentarlo.

## zh-CN

- **集成请求。** 设备管理服务拒绝某个凭据后，尚未完成的身份验证不会再将该凭据写回缓存。如果解码器查询失败时，缓存的解码方案已达到 15 分钟的有效期上限，发送方会收到 HTTP 503 响应，可以重试。
