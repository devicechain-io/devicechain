---
section: whats-new
---

## en

- **Tenant and tier edit conflicts.** After the rollout, when another operator saves first, the console keeps your tenant or tier form draft and asks you to review the latest settings before retrying. This protects changes such as a new two-factor authentication requirement when someone else edits a tier limit. A conflicting tier reorder reloads the current order instead. GraphQL clients can send the record’s `revision` as `expectedRevision` or the original tier order as `expectedOrder` when reordering. A mismatch returns `CONFLICT`. Omitting these checks leaves the update unconditional.

## es

- **Conflictos al editar inquilinos y niveles.** Tras el despliegue, si otro operador guarda primero, la consola conserva el borrador de su formulario de inquilino o nivel y le pide que revise la configuración más reciente antes de volver a intentarlo. Así, al editar un límite de un nivel se respeta un nuevo requisito de autenticación de dos factores. Un reordenamiento de niveles en conflicto vuelve a cargar el orden actual. Los clientes GraphQL pueden enviar la `revision` del registro como `expectedRevision` o el orden original de los niveles como `expectedOrder` al reordenarlos. Si no coinciden, se devuelve `CONFLICT`. Si se omiten estas comprobaciones, la actualización se aplica sin condiciones.

## zh-CN

- **租户和等级编辑冲突。** 升级完成后，如果其他操作人员先保存了更改，控制台会保留您的租户或等级表单草稿，并提示您查看最新设置后重试。例如，修改等级限额时，不会覆盖他人刚启用的双因素身份验证要求。冲突的等级重排序则会重新加载当前顺序。GraphQL 客户端可以将记录的 `revision` 作为 `expectedRevision` 提交，或在调整等级顺序时将原顺序作为 `expectedOrder` 提交。若不匹配，系统会返回 `CONFLICT`。省略这些检查时，更新将无条件执行。
