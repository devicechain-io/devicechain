---
section: whats-new
---

## en

- Provider enrollment returns HTTP 403 for rejected credentials and for failures inside the enrollment transaction before the temporary password is verified, including when the password-attempt store is unavailable. An initial account lookup failure can return HTTP 503. Check the user-management log for service failures reported as refusals.

## es

- La inscripción en el proveedor devuelve HTTP 403 cuando se rechazan las credenciales y cuando falla la transacción de inscripción antes de verificar la contraseña temporal, incluso si el almacén de intentos no está disponible. Si falla la consulta inicial de la cuenta, puede devolver HTTP 503. Consulte el registro de user-management para ver los fallos del servicio que se notifican como rechazos.

## zh-CN

- 提供方注册会在凭据被拒绝时返回 HTTP 403。注册事务中验证临时密码前的故障也返回 HTTP 403，包括密码尝试记录存储不可用的情况。初次查询账号失败可能返回 HTTP 503。请查看 user-management 日志，了解以拒绝形式报告的服务故障。
