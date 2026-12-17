---
section: before-upgrade
---

## en

- **Enable OAuth scope enforcement in a separate upgrade.** `dcctl upgrade` refuses to switch `instance.config.infrastructure.tokenAudience.unscopedClientCredentials` to `enforce` while changing service images, or while the instance stays on a release before v1.18. Keep `observe` while you upgrade to v1.18. Once all pods run the new images, run `dcctl upgrade` again with `--values` to enable enforcement at the same version and registry. The `--values` file replaces the recorded one, so keep your other settings in it.

## es

- **Activa la exigencia de ámbitos de OAuth en una actualización aparte.** `dcctl upgrade` rechaza el cambio de `instance.config.infrastructure.tokenAudience.unscopedClientCredentials` a `enforce` si también cambian las imágenes de los servicios o si la instancia sigue en una versión anterior a v1.18. Mantén `observe` mientras actualizas a v1.18. Cuando todos los pods ejecuten las imágenes nuevas, vuelve a ejecutar `dcctl upgrade` con `--values` para activar la opción sin cambiar la versión ni el registro. El archivo de `--values` sustituye al registrado, así que conserva en él tus demás ajustes.

## zh-CN

- **请单独执行一次升级来启用 OAuth 作用域强制检查。** 更换服务镜像时，或实例仍停留在 v1.18 之前的版本时，`dcctl upgrade` 会拒绝将 `instance.config.infrastructure.tokenAudience.unscopedClientCredentials` 切换为 `enforce`。升级到 v1.18 期间请保留 `observe`。待所有 Pod 都运行新镜像后，保持版本和镜像仓库不变，再次运行 `dcctl upgrade`，通过 `--values` 启用强制检查。`--values` 文件会替换已记录的配置，请在其中保留您的其他设置。
