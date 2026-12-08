---
section: whats-new
---

## en

- **Evidence downloads refuse a request body and check the grant again before sending.** A `GET` to `/api/device-management/bulk-change-evidence` that declares a body is refused with HTTP 400 and the connection is closed. `dcctl` and ordinary HTTP clients send no body and are unaffected. A member whose `fleet:export-evidence` grant is removed while their file is being prepared now receives `forbidden` instead of the file. A malformed change token, or a tenant that already has a download in progress, is refused before any membership check is made, and each tenant's membership checks are limited to two at a time per device-management replica. `dcctl bulk-change evidence verify` also rejects a file whose signing time is earlier than its capture time.

## es

- **Las descargas de evidencia rechazan un cuerpo de solicitud y vuelven a comprobar el permiso antes de enviar.** Un `GET` a `/api/device-management/bulk-change-evidence` que declara un cuerpo se rechaza con HTTP 400 y se cierra la conexión. `dcctl` y los clientes HTTP habituales no envían cuerpo y no se ven afectados. Un miembro al que se le quita el permiso `fleet:export-evidence` mientras se prepara su archivo recibe ahora `forbidden` en lugar del archivo. Un token de cambio mal formado, o un tenant que ya tiene una descarga en curso, se rechaza antes de hacer ninguna comprobación de membresía, y las comprobaciones de membresía de cada tenant se limitan a dos a la vez por réplica de device-management. `dcctl bulk-change evidence verify` también rechaza un archivo cuya hora de firma es anterior a su hora de captura.

## zh-CN

- **证据下载拒绝带请求体的请求，并在发送前再次检查授权。** 对 `/api/device-management/bulk-change-evidence` 发出的声明了请求体的 `GET` 会以 HTTP 400 被拒绝，并关闭连接。`dcctl` 和普通 HTTP 客户端不会发送请求体，不受影响。在文件准备期间被移除 `fleet:export-evidence` 授权的成员，现在会收到 `forbidden`，而不是文件。格式错误的变更令牌，或已有下载正在进行的租户，会在任何成员资格检查之前被拒绝；每个租户的成员资格检查在每个 device-management 副本上同时最多进行两个。`dcctl bulk-change evidence verify` 也会拒绝签名时间早于捕获时间的文件。
