---
section: before-upgrade
---

## en

- **AI inference.** If you set `inferenceRequestsPerMinute`, check that the rate stays positive when converted to requests per second. The service now rejects rates that round to zero at startup. Ordinary fractional rates and defaults are unchanged.
- **AI provider edits.** Editing a description preserves a concurrent disable. Failed key rotations leave the provider settings and version unchanged. When two administrators clear the same model assignment, only the one who removes it gets `true`.

## es

- **Inferencia de IA.** Si configura `inferenceRequestsPerMinute`, compruebe que la tasa siga siendo positiva al convertirla a solicitudes por segundo. Al iniciarse, el servicio ahora rechaza las tasas que se redondean a cero. Las tasas fraccionarias habituales y los valores predeterminados se mantienen.
- **Edición de proveedores de IA.** Editar una descripción ya no vuelve a activar un proveedor desactivado al mismo tiempo. Si falla la rotación de la clave, se conservan la configuración y la versión del proveedor. Si dos administradores eliminan la misma asignación de modelo, solo quien la elimina recibe `true`.

## zh-CN

- **AI 推理。** 如果设置了 `inferenceRequestsPerMinute`，请检查换算为每秒请求数后该值是否仍为正数。服务现在会在启动时拒绝换算后舍入为零的速率。常用的小数速率和默认值保持不变。
- **编辑 AI 提供商。** 修改描述时，如果另一位管理员同时停用了提供商，该提供商将保持停用状态。密钥轮换失败时，提供商的设置和版本保持不变。两位管理员同时清除同一模型分配时，只有实际清除该分配的管理员会收到 `true`。
