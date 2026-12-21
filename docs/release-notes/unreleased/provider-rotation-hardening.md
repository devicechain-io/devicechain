---
section: whats-new
---

## en

- **Provider console (Preview): safer credential rotation and abort.** While `dcctl fleet-manager provider rotate` runs, with or without `--abort`, the provider's latest Helm revision stays `pending-upgrade`, so an uninstall by an older dcctl refuses. Stop older dcctl automation before starting, and if a rotation is interrupted, repeat the same request even when its receipt already says complete. Every rotation and abort now checks that `log_parameter_max_length` and `log_parameter_max_length_on_error` are `0` for the fleet runtime login before the adoption key is sent. An abort of a `trust` rotation now checks the original CA and endpoint pins against the live external identity provider before it changes anything. The abort closes sign-in only after it has recorded its decision and proved again that no credential switched. A later rotation deletes an earlier replacement Secret only when dcctl recorded creating it, and otherwise asks you to check the Kubernetes audit log first.

## es

- **Consola del proveedor (vista previa): rotación y aborto de credenciales más seguros.** Mientras se ejecuta `dcctl fleet-manager provider rotate`, con o sin `--abort`, la última revisión de Helm del proveedor permanece en `pending-upgrade`, de modo que una desinstalación con un dcctl anterior se rechaza. Detén la automatización de dcctl anterior antes de empezar y, si se interrumpe una rotación, repite la misma solicitud aunque su recibo ya indique que se completó. Cada rotación y cada aborto comprueban ahora que `log_parameter_max_length` y `log_parameter_max_length_on_error` valen `0` para el usuario de ejecución de Fleet antes de enviar la clave de adopción. Abortar una rotación `trust` comprueba ahora la CA y los pines de endpoint originales contra el proveedor de identidad externo en vivo antes de cambiar nada. El aborto cierra el acceso solo después de registrar su decisión y de demostrar de nuevo que ninguna credencial cambió. Una rotación posterior elimina un Secret de reemplazo anterior solo si dcctl registró haberlo creado; si no, te pide revisar antes el registro de auditoría de Kubernetes.

## zh-CN

- **提供方控制台（预览）：更安全的凭据轮换与中止。** 运行 `dcctl fleet-manager provider rotate`（无论是否带 `--abort`）期间，提供方最新的 Helm 修订版保持 `pending-upgrade` 状态，因此旧版 dcctl 的卸载会被拒绝。开始之前请停止旧版 dcctl 自动化任务；如果轮换被中断，即使回执已显示完成，也请重复同一请求。现在每次轮换和中止在发送接管密钥之前，都会检查 Fleet 运行时登录角色的 `log_parameter_max_length` 和 `log_parameter_max_length_on_error` 是否为 `0`。中止 `trust` 轮换时，会先使用原 CA 和原端点固定值对在线外部身份提供方进行检查，然后才做任何更改。中止操作只有在记录其决定并再次证明没有凭据切换之后才会关闭登录。后续轮换只有在 dcctl 记录了自己创建较早的替换 Secret 时才会删除它，否则会要求你先查看 Kubernetes 审计日志。
