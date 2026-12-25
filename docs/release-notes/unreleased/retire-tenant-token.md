---
section: before-upgrade
---

## en

- **Deletion permanently retires a tenant token.** Before upgrading, stop reusing tokens and update provisioning scripts. Changing capitalization alone does not give a new tenant a fresh token, and a new token can no longer differ from a live tenant's only in capitalization. Existing tenants are not affected. The display name can stay the same. The database enforces this for old and new pods once the migration commits. Check existing tenants against deletion history for earlier reuse and compare active tokens without regard to capitalization before upgrading. A delayed deletion or message can still reach those tenants. After a restore, reconcile token history before creating tenants.

## es

- **La eliminación retira para siempre el identificador del inquilino.** Antes de actualizar, deja de reutilizar identificadores y adapta los scripts de aprovisionamiento. Cambiar solo las mayúsculas no basta para que un inquilino nuevo tenga un identificador sin usar, y un identificador nuevo tampoco puede diferir del de un inquilino activo solo en las mayúsculas. Los inquilinos existentes no se ven afectados. El nombre visible puede seguir siendo el mismo. Al confirmarse la migración, la base de datos aplica la regla a los pods antiguos y nuevos. Antes de actualizar, compara los inquilinos actuales con el historial de eliminaciones y busca identificadores activos que solo difieran en mayúsculas. Si ya se reutilizó un identificador, una eliminación o un mensaje tardío todavía puede afectar a ese inquilino. Tras una restauración, concilia el historial de identificadores antes de crear inquilinos.

## zh-CN

- **租户删除后，其标识令牌永久停用。** 升级前请停止重用令牌并更新自动配置脚本。新租户必须使用其他令牌，仅更改大小写也不行；新令牌也不能与现有租户的令牌仅大小写不同。现有租户不受影响。显示名称可以相同。迁移提交后，数据库会对新旧 Pod 同时执行此规则。升级前请对照删除历史检查现有租户，并检查是否有仅大小写不同的现用令牌。已重用令牌的租户仍可能受到延迟删除请求或消息的影响。恢复备份后，请先核对并补齐令牌历史，再创建租户。
