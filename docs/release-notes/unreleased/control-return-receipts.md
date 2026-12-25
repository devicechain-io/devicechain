---
section: whats-new
---

## en

- **Returning to SHADOW.** `returnTenantControlToShadow` requires `tenant:write`. For a tenant that does not enforce holds, the request completes immediately. For one that does, it also reopens the routes that enforcement closed.
- **Retrieve a SHADOW receipt.** To retrieve a saved receipt, retry as the same operator with the original `requestId`, reason, `expectedRevision` and `expectedEffectiveRevision` for that tenant, even if the current revisions have changed. For a tenant already explicitly in SHADOW, the system keeps a receipt only if the claims readiness census (`claimReadinessCensus.enabled`, off by default) confirms that all user-management pods run this release, up to 100 requests per policy revision. Without a saved receipt, a retry is evaluated as a new request.

## es

- **Volver a SHADOW.** `returnTenantControlToShadow` requiere `tenant:write`. Si el inquilino no aplica las retenciones, la solicitud se completa de inmediato. Si las aplica, también vuelve a abrir las rutas que la aplicación cerró.
- **Recupera un comprobante de SHADOW.** Para recuperar un comprobante guardado, vuelve a intentarlo como el mismo operador, con el `requestId`, el motivo, `expectedRevision` y `expectedEffectiveRevision` originales de ese inquilino, aunque las revisiones actuales hayan cambiado. Si el inquilino ya está explícitamente en SHADOW, el sistema guarda un comprobante solo si el censo de preparación (`claimReadinessCensus.enabled`, desactivado por defecto) confirma que todos los pods de user-management ejecutan esta versión, hasta 100 solicitudes por revisión de la política. Si no hay un comprobante guardado, el reintento se evalúa como una solicitud nueva.

## zh-CN

- **返回 SHADOW。** `returnTenantControlToShadow` 需要 `tenant:write` 权限。对于未强制执行控制保持的租户，请求会立即完成。对于正在强制执行的租户，它还会重新打开强制执行时关闭的路径。
- **获取 SHADOW 回执。** 如需获取已保存的回执，请由同一操作员使用该租户的原始 `requestId`、原因、`expectedRevision` 和 `expectedEffectiveRevision` 重试，即使当前修订号已经变化。如果租户已明确设为 SHADOW，只有在就绪普查（`claimReadinessCensus.enabled`，默认关闭）确认所有 user-management Pod 均运行此版本时，系统才会保留回执，每个策略修订版本最多保留 100 个。若无已保存的回执，重试会按新请求处理。
