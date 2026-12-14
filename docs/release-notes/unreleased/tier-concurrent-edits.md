---
section: whats-new
---

## en

- **Concurrent tier edits.** Once all user-management pods are upgraded, tier edits that omit `config` preserve concurrent limit changes. The updated console omits unchanged fields on tier edits. Two edits that both supply `config` still replace the settings as a whole. Tenant updates that omit `tierToken` preserve concurrent reassignments. Governance queries and the admin tenant list read each tenant and its tier together.

## es

- **Cambios simultáneos de nivel.** Una vez actualizados todos los pods de user-management, los cambios de nivel que omiten `config` conservan los límites modificados al mismo tiempo. Al editar un nivel, la consola actualizada omite los campos sin cambios. Si dos cambios incluyen `config`, cada uno sigue sustituyendo toda la configuración. Las actualizaciones de inquilinos que omiten `tierToken` respetan las reasignaciones simultáneas. Las consultas de gobernanza y la lista de inquilinos del panel de administración leen cada inquilino junto con su nivel.

## zh-CN

- **并发编辑租户等级。** 所有 user-management Pod 升级后，编辑等级时省略 `config` 即可保留同时保存的限额变更。新版控制台在编辑等级时会省略未修改的字段。如果两次编辑都提交了 `config`，每次仍会替换全部设置。更新租户时省略 `tierToken` 即可保留同时进行的等级调整。治理查询和管理控制台的租户列表会一起读取租户及其等级。
