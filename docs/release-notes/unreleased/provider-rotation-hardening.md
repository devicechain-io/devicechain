---
section: whats-new
---

## en

- **Provider console (Preview): safer credential rotation and abort.**
  - From just before `dcctl fleet-manager provider rotate` opens a rotation in its receipt until just after it records completion, with or without `--abort`, the provider's latest Helm revision stays `pending-upgrade`, so an uninstall started by an older dcctl in that interval refuses. Stop older dcctl automation before starting: an uninstall that already passed its check is not stopped.
  - After an interruption, repeat the same request. Once the receipt says complete, this only reconciles Helm status. It does not verify availability. If a route is missing, run a new rotation before upgrading to verify and republish both routes.
  - Rotation and abort report unsafe PostgreSQL parameter or plan logging settings. Keep the before-upgrade protections in place.
  - If dcctl lacks a Secret creation reply, check the Kubernetes API audit log and open the request with `--confirm-origin NAME=dcctl` or `NAME=foreign`. Both answers retain the old Secret. Omit the flag on resume and abort. Independently verify ownership and usage before manual cleanup.
  - Every abort checks the live external identity provider with the current CA and endpoint pins before it changes anything, and it closes sign-in only after recording its decision and proving again that no credential switched.

## es

- **Consola del proveedor (vista previa): rotación y aborto de credenciales más seguros.**
  - Desde justo antes de que `dcctl fleet-manager provider rotate` abra una rotación en su recibo hasta justo después de registrar que terminó, con o sin `--abort`, la última revisión de Helm del proveedor permanece en `pending-upgrade`, de modo que se rechaza una desinstalación iniciada en ese intervalo por un dcctl anterior. Detén la automatización de dcctl anterior antes de empezar: una desinstalación que ya pasó su comprobación no se detiene.
  - Tras una interrupción, repite la misma solicitud. Si el recibo ya indica que terminó, solo se concilia el estado de Helm, sin verificar la disponibilidad. Si falta una ruta, ejecuta una rotación nueva antes de actualizar para verificar y publicar ambas rutas.
  - La rotación y el aborto indican los ajustes inseguros de registro de parámetros o planes de PostgreSQL. Mantén las protecciones previas a la actualización.
  - Si falta una respuesta de creación, consulta la auditoría de la API de Kubernetes y abre la solicitud con `--confirm-origin NOMBRE=dcctl` o `NOMBRE=foreign`. Ambas respuestas conservan el Secret anterior. Omite la opción al reanudar o abortar. Verifica de manera independiente la propiedad y el uso antes de eliminarlo a mano.
  - Cada aborto comprueba el proveedor de identidad externo en vivo con la CA y los pines de endpoint actuales antes de cambiar nada, y cierra el acceso solo después de registrar su decisión y de demostrar de nuevo que ninguna credencial cambió.

## zh-CN

- **提供方控制台（预览）：更安全的凭据轮换与中止。**
  - 从 `dcctl fleet-manager provider rotate`（无论是否带 `--abort`）在回执中开启轮换之前，到它记录完成之后，提供方最新的 Helm 修订版保持 `pending-upgrade` 状态，因此旧版 dcctl 在此期间启动的卸载会被拒绝。开始之前请停止旧版 dcctl 自动化任务：已经通过检查的卸载不会被阻止。
  - 中断后请重复同一请求。如果回执已显示完成，重试只会核对并更新 Helm 状态，不会验证可用性。若缺少路由，请在升级前执行一次新轮换，验证并重新发布两条路由。
  - 轮换和中止会指出不安全的 PostgreSQL 参数或执行计划日志设置。请持续保留升级前的保护措施。
  - 若缺少创建响应，请查看 Kubernetes API 审计日志，并在发起请求时使用 `--confirm-origin 名称=dcctl` 或 `名称=foreign`。两种回答都会保留旧 Secret。恢复或中止时请省略此选项。手动清理前请独立验证所有者和使用情况。
  - 每次中止在做任何更改之前，都会使用当前 CA 和端点固定值检查在线外部身份提供方；并且只有在记录其决定并再次证明没有凭据切换之后，才会关闭登录。
