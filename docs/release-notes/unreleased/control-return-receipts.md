---
section: whats-new
---

## en

- **Returning to SHADOW.** Retry with the same request ID and inputs to retrieve your receipt.
  A different ID is refused while a return is queued or in progress. If the tenant is already
  explicitly in SHADOW, the request completes at once. Its receipt is kept only when the claim
  readiness census (`claimReadinessCensus.enabled`, off by default) proves that every
  user-management pod runs this release, and for at most 100 requests at one policy revision.
  Without a kept receipt, a retry is judged as a new request.

## es

- **Volver a SHADOW.** Reintente con el mismo ID de solicitud y los mismos datos para recuperar
  el comprobante. Se rechaza un ID diferente mientras haya un retorno en cola o en curso.
  Si el tenant ya está en SHADOW de forma explícita, la solicitud se completa de inmediato.
  Su comprobante solo se conserva cuando el censo de preparación (`claimReadinessCensus.enabled`,
  desactivado de forma predeterminada) demuestra que todos los pods de user-management ejecutan
  esta versión, y para un máximo de 100 solicitudes por revisión de la política. Si no se
  conserva el comprobante, un reintento se evalúa como una solicitud nueva.

## zh-CN

- **返回 SHADOW。** 使用相同的请求 ID 和参数重试即可获取原回执。返回请求排队或执行期间，
  系统会拒绝使用其他 ID 的返回请求。如果租户已明确设为 SHADOW，请求会立即完成。只有当就绪普查
  （`claimReadinessCensus.enabled`，默认关闭）证明所有 user-management Pod 都运行此版本时，
  系统才会保留该请求的回执，且每个策略修订版本最多保留 100 个。如果未保留回执，重试会按新请求处理。
