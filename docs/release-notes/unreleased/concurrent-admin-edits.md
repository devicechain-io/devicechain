---
section: whats-new
---

## en

- **Concurrent admin edits no longer undo each other.** Updating a role, an OAuth client's registration details or an identity provider connection now rejects a change that another administrator made between the service reading the record and writing it, so reload and apply your change again; before, the save quietly put back their fields. GraphQL clients can also send `expectedUpdatedAt` to `updateRole` to detect any change since the role was opened. Approving an identity provider's discovery document is refused the same way if the document changed in between. Editing a notification policy and renaming a notification channel now write only what you changed, so another administrator's change to other fields stays. If the item was deleted while you edited it, saving reports it as not found instead of bringing it back. Enabling or disabling an OAuth client changes only its enabled flag and reports not found if the client was deleted; concurrent changes to that flag are not rejected. Avoid concurrent edits until the affected services have finished upgrading.

## es

- **Las ediciones simultáneas de administración ya no se deshacen entre sí.** Al actualizar un rol, los datos de registro de un cliente OAuth o una conexión a un proveedor de identidad, ahora se rechaza un cambio que otra persona administradora hizo entre que el servicio leyó el registro y lo escribió: vuelve a cargarlo y aplica de nuevo tu cambio; antes, el guardado restauraba en silencio sus campos. Los clientes GraphQL también pueden enviar `expectedUpdatedAt` a `updateRole` para detectar cualquier cambio desde que se abrió el rol. Aprobar el documento de descubrimiento de un proveedor de identidad se rechaza del mismo modo si el documento cambió entretanto. Editar una política de notificaciones y renombrar un canal de notificaciones ahora escriben solo lo que cambiaste, así que se conserva el cambio de otro administrador en otros campos. Si el elemento se eliminó mientras lo editabas, al guardar se indica que no se encontró en lugar de volver a crearlo. Activar o desactivar un cliente OAuth cambia solo su indicador de habilitación y avisa de que no se encontró si el cliente se eliminó; los cambios simultáneos de ese indicador no se rechazan. Evita las ediciones simultáneas hasta que los servicios afectados terminen de actualizarse.

## zh-CN

- **管理员的并发编辑不再相互撤销。** 更新角色、OAuth 客户端的注册信息或身份提供商连接时，如果其他管理员在服务读取记录之后、写入之前修改了它，该更新现在会被拒绝，请重新加载后再次应用你的修改；以前，保存会悄悄还原对方修改的字段。GraphQL 客户端还可以向 `updateRole` 传入 `expectedUpdatedAt`，以检测自角色打开以来的任何变更。如果身份提供商的发现文档在此期间发生变化，批准该文档也会同样被拒绝。编辑通知策略和重命名通知渠道现在只写入你修改的内容，其他管理员对其他字段的修改会被保留。如果该项在你编辑期间被删除，保存时会提示找不到该项，而不会将其重新创建。启用或停用 OAuth 客户端只会修改其启用标志；如果客户端已被删除，则提示找不到，对该标志的并发修改不会被拒绝。在受影响的服务完成升级之前，请避免并发编辑。
