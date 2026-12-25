---
section: before-upgrade
order: 45
---

## en

- **Deleting a tenant retires its token for good.** Stop reusing tokens of deleted tenants, and update provisioning scripts that do. A new token can no longer equal a deleted or live tenant's token, and a difference in capitalization alone does not count. The display name can stay the same, and existing tenants are not affected.
  - Before you upgrade, compare your tenants with your deletion history. A tenant that was created with a reused token can still be reached by a delayed deletion or message of the earlier one. Also look for live tokens that differ only in capitalization.
  - After a restore, reconcile the token history before you create tenants.

## es

- **Eliminar un inquilino retira su token para siempre.** Deja de reutilizar los tokens de inquilinos eliminados y adapta los scripts de aprovisionamiento que lo hacen. Un token nuevo ya no puede coincidir con el de un inquilino eliminado o activo, y cambiar solo las mayúsculas no cuenta como diferencia. El nombre visible puede seguir siendo el mismo, y los inquilinos existentes no se ven afectados.
  - Antes de actualizar, compara tus inquilinos con el historial de eliminaciones. A un inquilino creado con un token reutilizado todavía puede llegarle una eliminación o un mensaje tardío del anterior. Busca también tokens activos que solo difieran en las mayúsculas.
  - Tras una restauración, concilia el historial de tokens antes de crear inquilinos.

## zh-CN

- **删除租户后，其令牌永久停用。** 请停止重用已删除租户的令牌，并更新这样做的自动配置脚本。新令牌不能再与已删除或现有租户的令牌相同，仅大小写不同也不行。显示名称可以相同，现有租户不受影响。
  - 升级前，请将现有租户与删除历史进行对照。使用重用令牌创建的租户，仍可能受到前一个租户的延迟删除请求或消息的影响。另请检查是否有仅大小写不同的现用令牌。
  - 恢复备份后，请先核对并补齐令牌历史，再创建租户。
