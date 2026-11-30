---
section: whats-new
---

## en

- **Database login diagnostics.** When a verify-only service cannot authenticate to PostgreSQL, its startup error now names the refused database login and explains that `dcctl upgrade` recreates it. After a restore, run `dcctl upgrade` to repair the area's login and credentials.

## es

- **Diagnóstico del acceso a la base de datos.** Cuando un servicio de solo verificación no puede autenticarse en PostgreSQL, el error de inicio ahora identifica el usuario rechazado e indica que `dcctl upgrade` lo vuelve a crear. Después de una restauración, ejecute `dcctl upgrade` para reparar el usuario y las credenciales del área.

## zh-CN

- **数据库登录诊断。** 当仅验证模式的服务无法通过 PostgreSQL 身份验证时，启动错误现在会指出被拒绝的数据库登录角色，并说明 `dcctl upgrade` 会重新创建该角色。恢复后，请运行 `dcctl upgrade`，修复该功能区域的登录角色和凭据。
