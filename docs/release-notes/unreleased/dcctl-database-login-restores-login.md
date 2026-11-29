---
section: whats-new
---

## en

- **`dcctl` restores sign-in on an instance's database login that was disabled.** When `dcctl bootstrap` re-runs over an instance, or `dcctl upgrade` converges an area's own database login, it now also re-enables sign-in (`LOGIN`) on that login if it was switched to `NOLOGIN` outside `dcctl`. Before, the run set the password and the connection limit, reported success, and left the services with a login they could not sign in as. Nothing needs to change; a login that was never altered is unaffected.

## es

- **`dcctl` restablece el inicio de sesión en un login de base de datos de la instancia que fue deshabilitado.** Cuando `dcctl bootstrap` se vuelve a ejecutar sobre una instancia, o `dcctl upgrade` hace converger el login de base de datos propio de un área, ahora también vuelve a habilitar el inicio de sesión (`LOGIN`) en ese login si se cambió a `NOLOGIN` fuera de `dcctl`. Antes, la ejecución fijaba la contraseña y el límite de conexiones, informaba éxito y dejaba a los servicios con un login con el que no podían iniciar sesión. No hay que cambiar nada; un login que nunca se modificó no se ve afectado.

## zh-CN

- **`dcctl` 会恢复被禁用的实例数据库登录的登录能力。** 当 `dcctl bootstrap` 在某个实例上重新运行，或 `dcctl upgrade` 收敛某个功能区自己的数据库登录时，如果该登录在 `dcctl` 之外被改为 `NOLOGIN`，现在也会重新启用其登录能力（`LOGIN`）。此前，运行会设置密码和连接上限并报告成功，却让服务拿到一个无法登录的账号。无需任何改动；从未被修改过的登录不受影响。
