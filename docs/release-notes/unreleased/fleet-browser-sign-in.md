---
section: whats-new
order: 550
---

## en

- **Fleet provider console (Preview).** The optional Fleet provider now has a web console with its own sign-in. Users with a project grant can view the inventory and accept plans for observation. Accepting a plan records a review and changes nothing on the instance. Sign-in uses DeviceChain accounts and, if you want, an external OpenID Connect issuer.
  - To install it, [prepare the two provider databases](https://docs.devicechain.io/deployment/fleet-provider-databases), then use the `dcctl fleet-manager provider` commands: `bootstrap`, `install`, `enroll`, `finalize`, and `install` again to publish. `--dry-run` previews an install. The console stays private until dcctl has checked every endpoint over HTTPS. See [Publish the provider console](https://docs.devicechain.io/deployment/fleet-manager#provider-console).
  - `provider rotate` replaces a database password, the adoption key, the signing key or the issuer trust, and `--abort` undoes a rotation that has not switched anything yet. Plan a sign-in outage. See [Rotate a credential](https://docs.devicechain.io/deployment/fleet-provider-databases#rotate).
  - `provider uninstall` keeps the observer and the databases, so you can install the console again. `provider restore` brings back a matching pair of database backups. Some orders are not supported yet: after a restore or a reinstall you cannot upgrade or rotate, and after a rotation you cannot uninstall.
  - `provider upgrade` can only repair a console that already runs the same v2 release as dcctl. v2.0.0 has no approved path to a later release.
  - The identity that runs dcctl needs cluster-wide `get` on `nodes`. Do not use a v1.18 dcctl on a console installed by v2.0: its uninstall leaves routes, databases, keys and Secrets behind.

## es

- **Consola del proveedor de flota (vista previa).** El proveedor de flota opcional tiene ahora una consola web con su propio inicio de sesión. Los usuarios con permiso sobre un proyecto pueden consultar el inventario y aceptar planes de observación. Aceptar un plan registra una revisión y no cambia nada en la instancia. El inicio de sesión usa cuentas de DeviceChain y, si quieres, un emisor externo de OpenID Connect.
  - Para instalarla, [prepara las dos bases de datos del proveedor](https://docs.devicechain.io/es/deployment/fleet-provider-databases) y usa los comandos `dcctl fleet-manager provider`: `bootstrap`, `install`, `enroll`, `finalize` y otra vez `install` para publicarla. `--dry-run` previsualiza una instalación. La consola permanece privada hasta que dcctl ha comprobado todos los puntos de conexión por HTTPS. Consulta [Publicar la consola del proveedor](https://docs.devicechain.io/es/deployment/fleet-manager#provider-console).
  - `provider rotate` sustituye una contraseña de base de datos, la clave de adopción, la clave de firma o la confianza del emisor, y `--abort` deshace una rotación que todavía no ha cambiado nada. Prevé una interrupción del inicio de sesión. Consulta [Rotar una credencial](https://docs.devicechain.io/es/deployment/fleet-provider-databases#rotate).
  - `provider uninstall` conserva el observador y las bases de datos, así que puedes volver a instalar la consola. `provider restore` recupera una pareja de copias de seguridad de las bases de datos. Algunas secuencias todavía no se admiten: después de restaurar o reinstalar no puedes actualizar ni rotar, y después de rotar no puedes desinstalar.
  - `provider upgrade` solo puede reparar una consola que ya ejecuta la misma versión v2 que dcctl. v2.0.0 no tiene ninguna ruta aprobada hacia una versión posterior.
  - La identidad que ejecuta dcctl necesita `get` sobre `nodes` en todo el clúster. No uses dcctl v1.18 con una consola instalada por la v2.0: su desinstalación deja rutas, bases de datos, claves y Secrets.

## zh-CN

- **舰队提供方控制台（预览）。** 可选的舰队提供方现在有了自己的网页控制台和登录。拥有项目授权的用户可以查看清单并接受仅用于观察的计划。接受计划只会记录一次审核，不会更改实例。登录使用 DeviceChain 账号，也可以选用外部 OpenID Connect 签发方。
  - 安装时，先[准备提供方的两个数据库](https://docs.devicechain.io/zh-CN/deployment/fleet-provider-databases)，再依次使用 `dcctl fleet-manager provider` 的 `bootstrap`、`install`、`enroll`、`finalize` 命令，最后再次运行 `install` 进行发布。`--dry-run` 可预览安装。在 dcctl 通过 HTTPS 检查完所有端点之前，控制台不会对外公开。参见[发布提供方控制台](https://docs.devicechain.io/zh-CN/deployment/fleet-manager#provider-console)。
  - `provider rotate` 可更换数据库密码、接管密钥、签名密钥或签发方信任，`--abort` 可撤销尚未切换任何凭据的轮换。请预留登录中断时间。参见[轮换凭据](https://docs.devicechain.io/zh-CN/deployment/fleet-provider-databases#rotate)。
  - `provider uninstall` 会保留观察器和数据库，因此可以重新安装控制台。`provider restore` 可恢复一对匹配的数据库备份。部分操作顺序尚不支持：恢复或重新安装之后不能升级或轮换，轮换之后不能卸载。
  - `provider upgrade` 只能修复已与 dcctl 运行同一 v2 版本的控制台。v2.0.0 没有获准升级到更高版本的路径。
  - 运行 dcctl 的身份需要对 `nodes` 具有集群级 `get` 权限。请勿对 v2.0 安装的控制台使用 v1.18 版 dcctl：它的卸载会遗留路由、数据库、密钥和 Secret。
