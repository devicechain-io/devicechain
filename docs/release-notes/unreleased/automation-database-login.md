---
section: before-upgrade
---

## en

- **The automation area signs in to the relational store as a login of its own, and its schema is applied by a migration Job.** Its pods sign in as `<id>_automation`, which owns nothing and may only read and write the rows the area uses; they never use the instance's database login, and they issue no schema changes. They check the database's privileges at startup and refuse to serve if the login can do more than that. The schema is applied by `<id>-automation-migrate`, a pre-install and pre-upgrade hook Job that signs in as the instance's login and grants the area's login exactly what it may do. Nothing changes for an instance that does not run the area.
  - **`dcctl` creates the login and its Secret, `dci-<id>-rdb-automation`** (keys `username` and `password`), before the release. The automation pod does not start without it. An install that manages its own Secrets must create the login and the Secret, or name another Secret in `instance.areaDatabaseSecrets`; set `instance.areaDatabaseLoginGenerations.automation` to a new value whenever the password changes, so the area's pods restart onto it.
  - **The upgrade waits for the Job.** If it fails, the release fails, nothing is rolled, and `dcctl` prints the Job's log. Fix what it names and run the upgrade again: the Job re-applies only what is not applied yet. Its time limit and retries are `areaMigration.activeDeadlineSeconds` and `areaMigration.backoffLimit`.
  - **The area's connection pool is held by its own login**, not the instance's, and the instance's login needs two more connections for the Job. The upgrade's budget check counts both logins, and on a store with no room for them it is refused before anything is changed.

## es

- **El área de automatización inicia sesión en el almacén relacional con un usuario propio, y un Job de migración aplica su esquema.** Sus pods inician sesión como `<id>_automation`, que no es propietario de nada y solo puede leer y escribir las filas que usa el área; nunca usan el usuario de base de datos de la instancia y no realizan cambios de esquema. Al arrancar comprueban los privilegios de la base de datos y se niegan a atender si el usuario puede hacer más que eso. El esquema lo aplica `<id>-automation-migrate`, un Job de tipo hook de preinstalación y preactualización que inicia sesión con el usuario de la instancia y concede al usuario del área exactamente lo que puede hacer. Nada cambia para una instancia que no ejecuta el área.
  - **`dcctl` crea el usuario y su Secret, `dci-<id>-rdb-automation`** (claves `username` y `password`), antes de la publicación. El pod de automatización no arranca sin él. Una instalación que gestiona sus propios Secrets debe crear el usuario y el Secret, o nombrar otro Secret en `instance.areaDatabaseSecrets`; defina `instance.areaDatabaseLoginGenerations.automation` con un valor nuevo cada vez que cambie la contraseña, para que los pods del área se reinicien con ella.
  - **La actualización espera al Job.** Si falla, la publicación falla, no se renueva nada y `dcctl` muestra el registro del Job. Corrija lo que indica y vuelva a ejecutar la actualización: el Job solo vuelve a aplicar lo que aún no está aplicado. Su límite de tiempo y sus reintentos son `areaMigration.activeDeadlineSeconds` y `areaMigration.backoffLimit`.
  - **El grupo de conexiones del área lo mantiene su propio usuario**, no el de la instancia, y el usuario de la instancia necesita dos conexiones más para el Job. La comprobación de presupuesto de la actualización cuenta ambos usuarios y, en un almacén sin espacio para ellos, se rechaza antes de cambiar nada.

## zh-CN

- **自动化区域使用自己的登录名登录关系存储，其模式由一个迁移 Job 应用。** 它的 Pod 以 `<id>_automation` 身份登录，该登录名不拥有任何对象，只能读写该区域使用的行；它们从不使用实例的数据库登录名，也不会执行任何模式变更。它们在启动时检查数据库权限，如果该登录名的权限超出上述范围，就拒绝提供服务。模式由 `<id>-automation-migrate` 应用，这是一个安装前和升级前的钩子 Job，它以实例的登录名登录，并只授予该区域登录名其被允许的权限。未运行该区域的实例不受任何影响。
  - **`dcctl` 会在发布之前创建该登录名及其 Secret `dci-<id>-rdb-automation`**（键 `username` 和 `password`）。没有它，自动化 Pod 无法启动。自行管理 Secret 的安装必须创建该登录名和 Secret，或在 `instance.areaDatabaseSecrets` 中指定另一个 Secret；每当密码更改时，请将 `instance.areaDatabaseLoginGenerations.automation` 设置为新值，以便该区域的 Pod 使用新密码重新启动。
  - **升级会等待该 Job。** 如果它失败，发布即失败，不会滚动任何内容，`dcctl` 会打印该 Job 的日志。请修复其中指出的问题，然后重新运行升级：该 Job 只会重新应用尚未应用的内容。其时间限制和重试次数分别为 `areaMigration.activeDeadlineSeconds` 和 `areaMigration.backoffLimit`。
  - **该区域的连接池由它自己的登录名持有**，而不是实例的登录名；实例的登录名则需要为该 Job 多预留两个连接。升级的预算检查会同时计算这两个登录名，如果存储没有足够空间，升级会在更改任何内容之前被拒绝。
