---
section: whats-new
---

## en

- **LwM2M registration during tenant purge.** A device with a recent registration could get `2.01 Created` on a rapid re-registration and briefly resume observations while its tenant was being purged. Once the server knows about the purge, a rapid re-registration that would previously have succeeded now ends the session and returns `4.03 Forbidden`, the same response as for a fresh registration during purge.

## es

- **Registro LwM2M durante la purga de un inquilino.** Durante la purga de su inquilino, un dispositivo con un registro reciente podía recibir `2.01 Created` al volver a registrarse enseguida y reanudar brevemente las observaciones. Una vez que el servidor detecta la purga, un nuevo intento inmediato que antes habría tenido éxito ahora cierra la sesión y recibe `4.03 Forbidden`, la misma respuesta que para un registro nuevo durante la purga.

## zh-CN

- **租户清除期间的 LwM2M 注册。** 在租户清除期间，近期已完成注册的设备若立即重新注册，可能会收到 `2.01 Created` 并短暂恢复观察。服务器获知清除已开始后，会结束原本可以立即重新注册的设备会话，并返回 `4.03 Forbidden`，与清除期间首次注册时的响应一致。
