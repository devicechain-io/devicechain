---
section: before-upgrade
---

## en

- **Area-bound mint after disable.** When user-management has no area-bound credential mount configured, its internal area-bound token endpoint now returns 401 and counts the request as `area="other",result="bad_credential"`. Stale callers of a disabled area can therefore trigger `AreaMintBadCredentialsSustained`. A configured mount whose credential is missing, unreadable, or invalid still returns 503 without incrementing the counter. Callers continue retrying and recover after re-enable; older pods retain their 503 response during a rolling upgrade.

## es

- **Emisión de tokens tras deshabilitar un área.** Cuando user-management no tiene configurado ningún montaje de credenciales por área, su endpoint interno de tokens por área devuelve ahora 401 y cuenta la solicitud como `area="other",result="bad_credential"`. Por ello, los clientes con credenciales antiguas de un área deshabilitada pueden activar `AreaMintBadCredentialsSustained`. Un montaje configurado cuya credencial falta, no se puede leer o no es válida sigue devolviendo 503 sin incrementar el contador. Los clientes siguen reintentando y se recuperan al volver a habilitar el área; los pods antiguos mantienen la respuesta 503 durante una actualización gradual.

## zh-CN

- **禁用区域后的令牌签发。** 当 user-management 未配置任何区域凭据挂载时，其内部区域令牌端点现在返回 401，并将请求计为 `area="other",result="bad_credential"`。因此，仍使用已禁用区域旧凭据的调用方可能触发 `AreaMintBadCredentialsSustained`。如果已配置挂载，但凭据缺失、无法读取或无效，端点仍返回 503，且不增加计数器。调用方会继续重试，并在重新启用区域后恢复；滚动升级期间，旧 Pod 仍返回 503。
