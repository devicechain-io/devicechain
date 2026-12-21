---
section: whats-new
---

## en

- **Provider console (Preview): safer credential rotation and abort.**
  - From just before `dcctl fleet-manager provider rotate` opens a rotation in its receipt until just after it records completion, with or without `--abort`, the provider's latest Helm revision stays `pending-upgrade`, so an uninstall started by an older dcctl in that interval refuses. Stop older dcctl automation before starting: an uninstall that already passed its check is not stopped.
  - If a run is interrupted, repeat the same request even when its receipt already says complete. That finishes the Helm write, also when a recorded route has disappeared in the meantime, which is reported.
  - Every rotation and abort checks that `log_parameter_max_length` and `log_parameter_max_length_on_error` are `0` for the fleet runtime login before the adoption key is sent, and names those settings when it refuses. Keep the login out of parameter auditing and SQL-logging proxies as well.
  - A new rotation proves, before it writes anything, that dcctl created each Secret it will retire. When it cannot (a receipt from an earlier dcctl, or a create reply that was lost), it names them. After checking the Kubernetes API audit log, repeat with `--confirm-origin NAME=dcctl`, or `NAME=foreign` to keep a Secret dcctl did not create in place.
  - Every abort checks the live external identity provider with the current CA and endpoint pins before it changes anything, and it closes sign-in only after recording its decision and proving again that no credential switched.

## es

- **Consola del proveedor (vista previa): rotación y aborto de credenciales más seguros.**
  - Desde justo antes de que `dcctl fleet-manager provider rotate` abra una rotación en su recibo hasta justo después de registrar que terminó, con o sin `--abort`, la última revisión de Helm del proveedor permanece en `pending-upgrade`, de modo que se rechaza una desinstalación iniciada en ese intervalo por un dcctl anterior. Detén la automatización de dcctl anterior antes de empezar: una desinstalación que ya pasó su comprobación no se detiene.
  - Si se interrumpe una ejecución, repite la misma solicitud aunque su recibo ya indique que se completó. Así se termina la escritura de Helm, también cuando una ruta registrada ha desaparecido entretanto, lo que se informa.
  - Cada rotación y cada aborto comprueban que `log_parameter_max_length` y `log_parameter_max_length_on_error` valen `0` para el usuario de ejecución de Fleet antes de enviar la clave de adopción, y nombran esos ajustes cuando se niegan. Mantén además ese usuario fuera de la auditoría de parámetros y de los proxies que registran SQL.
  - Una rotación nueva demuestra, antes de escribir nada, que dcctl creó cada Secret que va a retirar. Cuando no puede (un recibo de un dcctl anterior o una respuesta de creación perdida), los nombra. Tras revisar el registro de auditoría de la API de Kubernetes, repite con `--confirm-origin NOMBRE=dcctl`, o `NOMBRE=foreign` para conservar un Secret que dcctl no creó.
  - Cada aborto comprueba el proveedor de identidad externo en vivo con la CA y los pines de endpoint actuales antes de cambiar nada, y cierra el acceso solo después de registrar su decisión y de demostrar de nuevo que ninguna credencial cambió.

## zh-CN

- **提供方控制台（预览）：更安全的凭据轮换与中止。**
  - 从 `dcctl fleet-manager provider rotate`（无论是否带 `--abort`）在回执中开启轮换之前，到它记录完成之后，提供方最新的 Helm 修订版保持 `pending-upgrade` 状态，因此旧版 dcctl 在此期间启动的卸载会被拒绝。开始之前请停止旧版 dcctl 自动化任务：已经通过检查的卸载不会被阻止。
  - 如果运行被中断，即使回执已显示完成，也请重复同一请求。这会完成 Helm 写入，即使某条已记录的路由在此期间消失也是如此，并会报告该情况。
  - 现在每次轮换和中止在发送接管密钥之前，都会检查 Fleet 运行时登录角色的 `log_parameter_max_length` 和 `log_parameter_max_length_on_error` 是否为 `0`，拒绝时会指出这些设置。同时请让该登录角色不受参数审计，也不经过记录 SQL 的代理。
  - 新的轮换在写入任何内容之前，会先证明它将退役的每个 Secret 都由 dcctl 创建。无法证明时（早期 dcctl 的回执，或创建响应丢失），会列出这些 Secret。查看 Kubernetes API 审计日志后，使用 `--confirm-origin 名称=dcctl` 重试，或使用 `名称=foreign` 保留并非由 dcctl 创建的 Secret。
  - 每次中止在做任何更改之前，都会使用当前 CA 和端点固定值检查在线外部身份提供方；并且只有在记录其决定并再次证明没有凭据切换之后，才会关闭登录。
