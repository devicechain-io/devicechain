---
section: whats-new
---

## en

- **Returning to SHADOW.** Enforcement is off in this build. Eligible local requests complete immediately. A return that needs the owning services reports `RECOVERY_REQUIRED`.
- **Retrieve a SHADOW receipt.** Retry with the same request ID and inputs. For a tenant already explicitly in SHADOW, the system keeps a receipt only if the claims readiness census (`claimReadinessCensus.enabled`, off by default) confirms that all user-management pods run this release, up to 100 requests per policy revision. Without a saved receipt, a retry is evaluated as a new request.

## es

- **Volver a SHADOW.** La aplicación de las reglas de control está desactivada en esta compilación. Las solicitudes locales que cumplen los requisitos se completan de inmediato. Si el retorno necesita los servicios responsables, devuelve `RECOVERY_REQUIRED`.
- **Recupera un comprobante de SHADOW.** Reintenta con el mismo ID de solicitud y los mismos datos. Si el tenant ya está explícitamente en SHADOW, el sistema guarda un comprobante solo si el censo de preparación (`claimReadinessCensus.enabled`, desactivado por defecto) confirma que todos los pods de user-management ejecutan esta versión, hasta 100 solicitudes por revisión de la política. Si no hay un comprobante guardado, el reintento se evalúa como una solicitud nueva.

## zh-CN

- **返回 SHADOW。** 此构建已关闭控制规则的强制执行。符合条件的本地请求会立即完成。需要由负责的服务处理的返回请求会报告 `RECOVERY_REQUIRED`。
- **获取 SHADOW 回执。** 使用相同的请求 ID 和参数重试。如果租户已明确设为 SHADOW，只有在就绪普查（`claimReadinessCensus.enabled`，默认关闭）确认所有 user-management Pod 均运行此版本时，系统才会保留回执，每个策略修订版本最多保留 100 个。若无已保存的回执，重试会按新请求处理。
