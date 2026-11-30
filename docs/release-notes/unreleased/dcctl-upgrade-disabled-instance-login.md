---
section: whats-new
---

## en

- **`dcctl upgrade` re-enables a disabled instance database login, after checking the budget.** When an instance's own database login was switched to `NOLOGIN` outside `dcctl`, an upgrade that did not change its connection limit used to leave it disabled and go on to the rollout: the pods' existing pooled connections kept working, but every new connection, starting with the new pods', was refused. The upgrade now treats a disabled login like one it is about to create. Before anything changes, it checks that the relational store has room for the login's connections, and refuses with a message naming the disabled login if it does not. When there is room, it re-enables sign-in (`LOGIN`) before the rollout and keeps the login's password. A login that was never altered is unaffected.

## es

- **`dcctl upgrade` rehabilita un login de base de datos de instancia deshabilitado tras comprobar el presupuesto.** Si el login de base de datos propio de una instancia se había cambiado a `NOLOGIN` fuera de `dcctl`, una actualización que no cambiaba su límite de conexiones lo dejaba deshabilitado y continuaba con el despliegue: las conexiones agrupadas que ya tenían los pods seguían funcionando, pero se rechazaba toda conexión nueva, empezando por las de los pods nuevos. Ahora la actualización trata un login deshabilitado como uno que va a crear. Antes de cambiar nada, comprueba que el almacén relacional tiene espacio para las conexiones del login y, si no lo tiene, lo rechaza con un mensaje que nombra el login deshabilitado. Si hay espacio, vuelve a habilitar el inicio de sesión (`LOGIN`) antes del despliegue y mantiene la contraseña del login. Un login que nunca se modificó no se ve afectado.

## zh-CN

- **`dcctl upgrade` 在检查预算后重新启用已禁用的实例数据库登录。** 如果实例自己的数据库登录在 `dcctl` 之外被改为 `NOLOGIN`，以前不改变其连接上限的升级会让它保持禁用并继续发布：Pod 已有的连接池连接仍然可用，但所有新连接（首先是新 Pod 的连接）都会被拒绝。现在升级会把已禁用的登录当作即将创建的登录来处理。在做任何改动之前，它会检查关系存储是否有余量容纳该登录的连接；没有余量时会拒绝，并在消息中指出该登录已被禁用。有余量时，它会在发布之前重新启用登录（`LOGIN`），并保留该登录的密码。从未被改动过的登录不受影响。
