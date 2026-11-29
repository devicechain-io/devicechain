---
section: whats-new
---

## en

- **`dcctl upgrade` admits a disabled area database login again before it re-enables it.** An area's own database login that was switched to `NOLOGIN` outside `dcctl` no longer counts against the relational store's connection budget, so another instance may since have been given its connections. An upgrade that re-enables it now checks the budget first, and refuses before anything changes when the store has no room, instead of restoring the login past the budget. Separately, a login that `dcctl` refuses (for example, one that was given a role membership it never grants) is now refused before it is touched: it keeps its password and stays disabled, instead of being re-enabled and given its Secret's password before the refusal.

## es

- **`dcctl upgrade` vuelve a admitir un login de base de datos de área deshabilitado antes de rehabilitarlo.** El login de base de datos propio de un área que se cambió a `NOLOGIN` fuera de `dcctl` deja de contar en el presupuesto de conexiones del almacén relacional, por lo que otra instancia puede haber recibido desde entonces sus conexiones. Una actualización que lo rehabilita ahora comprueba primero el presupuesto y, si el almacén no tiene espacio, lo rechaza antes de cambiar nada, en lugar de restaurar el login por encima del presupuesto. Por otra parte, un login que `dcctl` rechaza (por ejemplo, uno al que se le dio una pertenencia a un rol que nunca concede) ahora se rechaza antes de modificarlo: conserva su contraseña y sigue deshabilitado, en lugar de rehabilitarse y recibir la contraseña de su Secret antes del rechazo.

## zh-CN

- **`dcctl upgrade` 在重新启用已禁用的功能区数据库登录之前会重新对其进行准入。** 功能区自己的数据库登录若在 `dcctl` 之外被改为 `NOLOGIN`，就不再计入关系存储的连接预算，因此其连接可能已被分配给其他实例。重新启用它的升级现在会先检查预算；存储没有余量时，会在任何改动发生之前拒绝，而不会让该登录超出预算地恢复。另外，`dcctl` 拒绝的登录（例如被授予了 `dcctl` 从不授予的角色成员关系的登录）现在会在被改动之前就被拒绝：它保留原密码并保持禁用，而不会在拒绝之前被重新启用并设置为其 Secret 中的密码。
