---
section: whats-new
---

## en

- **Concurrent admin edits no longer undo each other.** Saving a role, an OAuth client or an identity provider connection that someone else changed after you opened it is now refused as a conflict, so reload and apply your change again; before, the save quietly put back their fields. Approving an identity provider's discovery document is refused the same way if the document was refreshed in between. Editing a notification policy and renaming a notification channel now write only what you changed, so another administrator's change to other fields stays. If the item was deleted while you edited it, saving reports it as not found instead of bringing it back.

## es

- **Las ediciones simultáneas de administración ya no se deshacen entre sí.** Guardar un rol, un cliente OAuth o una conexión a un proveedor de identidad que otra persona cambió después de que lo abrieras ahora se rechaza como un conflicto: vuelve a cargarlo y aplica de nuevo tu cambio; antes, el guardado restauraba en silencio sus campos. Aprobar el documento de descubrimiento de un proveedor de identidad se rechaza del mismo modo si el documento se actualizó entretanto. Editar una política de notificaciones y renombrar un canal de notificaciones ahora escriben solo lo que cambiaste, así que se conserva el cambio de otro administrador en otros campos. Si el elemento se eliminó mientras lo editabas, al guardar se indica que no se encontró en lugar de volver a crearlo.

## zh-CN

- **管理员的并发编辑不再相互撤销。** 保存在你打开之后已被他人修改的角色、OAuth 客户端或身份提供商连接时，现在会作为冲突被拒绝，请重新加载后再次应用你的修改；以前，保存会悄悄还原对方修改的字段。如果身份提供商的发现文档在此期间被刷新，批准该文档也会同样被拒绝。编辑通知策略和重命名通知渠道现在只写入你修改的内容，其他管理员对其他字段的修改会被保留。如果该项在你编辑期间被删除，保存时会提示找不到该项，而不会将其重新创建。
