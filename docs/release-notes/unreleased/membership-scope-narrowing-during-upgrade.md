---
section: before-upgrade
---

## en

- **Re-check member scopes narrowed during the upgrade.** While older and upgraded user-management pods run side by side, two edits to the same membership can interleave. An operator narrows a member's scope on an older pod, and at the same moment the tenant's administrator saves that member's previous, wider scope again on an upgraded pod. The wider scope can then stay in place. Once every pod runs the new release, the two edits are serialized. If you narrowed a member's scope while the upgrade was rolling out, confirm it after the upgrade completes.

## es

- **Vuelva a comprobar los alcances de miembros restringidos durante la actualización.** Mientras los pods de user-management antiguos y actualizados funcionan a la vez, dos ediciones de la misma membresía pueden intercalarse. Un operador restringe el alcance de un miembro en un pod antiguo y, en ese mismo momento, el administrador del inquilino vuelve a guardar el alcance anterior, más amplio, de ese miembro en un pod actualizado. El alcance más amplio puede entonces mantenerse. Cuando todos los pods ejecutan la nueva versión, las dos ediciones se serializan. Si restringió el alcance de un miembro mientras se desplegaba la actualización, confírmelo cuando termine.

## zh-CN

- **请复查升级期间收窄的成员范围。** 在新旧 user-management Pod 同时运行期间，对同一成员资格的两次编辑可能交错执行。运维人员在旧 Pod 上收窄某成员的范围，与此同时，租户管理员在已升级的 Pod 上再次保存该成员此前较宽的范围，较宽的范围就可能被保留下来。所有 Pod 都运行新版本后，这两类编辑会串行执行。如果您在升级推出期间收窄过成员范围，请在升级完成后确认该范围。
