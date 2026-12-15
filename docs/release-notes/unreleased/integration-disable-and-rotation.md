---
section: whats-new
---

## en

- **Integration requests.** When a device lookup detects that an integration is disabled, pending authentication checks for the same token now return HTTP 403 instead of 401. Rotating one integration’s token no longer clears cached decoder plans or interrupts decoder refreshes for other integrations in the same tenant.

## es

- **Solicitudes de integración.** Cuando una consulta de dispositivo detecta que una integración está deshabilitada, las comprobaciones de autenticación pendientes para el mismo token ahora devuelven HTTP 403 en lugar de 401. Rotar el token de una integración ya no borra los planes de decodificación en caché ni interrumpe su actualización para otras integraciones del mismo inquilino.

## zh-CN

- **集成请求。** 设备查询发现集成已停用时，针对同一令牌且仍在进行的身份验证现在会返回 HTTP 403，而非 401。轮换某个集成的令牌时，不再清除同一租户下其他集成缓存的解码方案，也不会中断这些方案的刷新。
