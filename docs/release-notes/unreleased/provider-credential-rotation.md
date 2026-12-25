---
section: whats-new
---

## en

- **Provider console (Preview)**. Use `dcctl fleet-manager provider rotate` to replace issuer trust, either runtime database password, the project adoption key or the built-in signing key. Schedule a sign-in outage. For suspected compromise, add `--compromised` and review built-in grants before restoring them. A database password rotation ends every other session of that runtime login, and a compromised one also accepts a password a database administrator already set. Rotation and upgrade may follow each other in either order.

## es

- **Consola del proveedor (vista previa)**. Usa `dcctl fleet-manager provider rotate` para sustituir la confianza del emisor, la contraseña de ejecución de cualquiera de las dos bases, la clave de adopción del proyecto o la clave de firma integrada. Programa una pausa del acceso. Si sospechas una filtración, añade `--compromised` y revisa los permisos de cuentas integradas antes de restituirlos. Rotar una contraseña de base de datos termina todas las demás sesiones de ese usuario de ejecución, y una rotación con `--compromised` también acepta una contraseña que un administrador de base de datos ya haya puesto. La rotación y la actualización pueden seguirse en cualquier orden.

## zh-CN

- **提供方控制台（预览）**。使用 `dcctl fleet-manager provider rotate` 轮换签发方信任、任一数据库的运行时密码、项目接管密钥或内置签名密钥。请安排暂停登录的维护窗口。如怀疑凭据泄露，请添加 `--compromised`，并在恢复内置账号授权前进行复核。轮换数据库密码会结束该运行时账号的其他所有会话；泄露后的轮换还会接受数据库管理员已设置的密码。轮换和升级可以按任意顺序先后执行。
