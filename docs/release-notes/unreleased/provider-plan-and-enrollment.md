---
section: whats-new
---

## en

- **Fleet provider setup (Preview).** Use an HTTPS origin such as `https://login.example.org` or `https://login.example.org:8443` for the built-in issuer. Bootstrap rejects paths and trailing slashes before creating the realm. If enrollment returns HTTP 503, check service availability before retrying. A rejected credential still returns HTTP 403. So does a failure before the temporary password is checked: the user-management log then names the cause.

## es

- **Configuración del proveedor de flota (versión preliminar).** Use un origen HTTPS como `https://login.example.org` o `https://login.example.org:8443` para el emisor integrado. La inicialización rechaza las rutas y las barras finales antes de crear el entorno de inicio de sesión. Si el registro devuelve HTTP 503, compruebe la disponibilidad del servicio antes de volver a intentarlo. Las credenciales rechazadas siguen devolviendo HTTP 403. Un fallo anterior a la comprobación de la contraseña temporal también devuelve HTTP 403: en ese caso, el registro de user-management indica la causa.

## zh-CN

- **配置机群提供商（预览版）。** 内置签发方应使用 HTTPS 源地址，例如 `https://login.example.org` 或 `https://login.example.org:8443`。如果地址包含路径或以斜杠结尾，初始化程序会在创建登录域之前拒绝该地址。若注册时返回 HTTP 503，请先检查服务是否可用再重试。凭据被拒绝时仍返回 HTTP 403。在校验临时密码之前发生的故障同样返回 HTTP 403，此时 user-management 日志会记录原因。
