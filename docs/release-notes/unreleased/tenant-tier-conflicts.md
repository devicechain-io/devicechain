---
section: whats-new
---

## en

- **Tenant and tier edit conflicts.** If another operator saves first, the console keeps your draft and asks you to review the latest settings before retrying. This protects changes such as a new two-factor authentication requirement when someone else edits a tier limit. GraphQL clients can send the record’s `revision` as `expectedRevision` or the original tier order as `expectedOrder` when reordering. A mismatch returns `CONFLICT`. Omitting these checks preserves the previous behavior.

## es

- **Conflictos al editar inquilinos y niveles.** Si otro operador guarda primero, la consola conserva su borrador y le pide que revise la configuración más reciente antes de volver a intentarlo. Así, al editar un límite de un nivel se respeta un nuevo requisito de autenticación de dos factores. Los clientes GraphQL pueden enviar la `revision` del registro como `expectedRevision` o el orden original de los niveles como `expectedOrder` al reordenarlos. Si no coinciden, se devuelve `CONFLICT`. Si se omiten estas comprobaciones, se conserva el comportamiento anterior.

## zh-CN

- **租户和等级编辑冲突。** 如果其他操作人员先保存了更改，控制台会保留您的草稿，并提示您查看最新设置后重试。例如，修改等级限额时，不会覆盖他人刚启用的双因素身份验证要求。GraphQL 客户端可以将记录的 `revision` 作为 `expectedRevision` 提交，或在调整等级顺序时将原顺序作为 `expectedOrder` 提交。若不匹配，系统会返回 `CONFLICT`。省略这些检查时，行为与之前相同。
