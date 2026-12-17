---
section: before-upgrade
---

## en

- **Enable OAuth scope enforcement in a separate upgrade.** `dcctl upgrade` refuses to switch `instance.config.infrastructure.tokenAudience.unscopedClientCredentials` to `enforce` while changing service images, or while any service runs a release before v1.18 or an image it cannot identify. The same applies to a `dcctl bootstrap` that is run again over existing services. Keep `observe` while you upgrade to v1.18. Once all pods run the new images, run `dcctl upgrade` again with `--values` to enable enforcement at the same version and registry. The `--values` file replaces the recorded one, so keep your other settings in it. If the setting was turned on outside `dcctl`, an upgrade without `--values` is refused instead of turning it off.

## es

- **Activa la exigencia de ámbitos de OAuth en una actualización aparte.** `dcctl upgrade` rechaza el cambio de `instance.config.infrastructure.tokenAudience.unscopedClientCredentials` a `enforce` si también cambian las imágenes de los servicios, o si algún servicio ejecuta una versión anterior a v1.18 o una imagen que no puede identificar. Lo mismo se aplica a un `dcctl bootstrap` que se repite sobre servicios existentes. Mantén `observe` mientras actualizas a v1.18. Cuando todos los pods ejecuten las imágenes nuevas, vuelve a ejecutar `dcctl upgrade` con `--values` para activar la opción sin cambiar la versión ni el registro. El archivo de `--values` sustituye al registrado, así que conserva en él tus demás ajustes. Si la opción se activó fuera de `dcctl`, una actualización sin `--values` se rechaza en lugar de desactivarla.

## zh-CN

- **请单独执行一次升级来启用 OAuth 作用域强制检查。** 更换服务镜像时，或有服务仍在运行 v1.18 之前的版本或无法识别的镜像时，`dcctl upgrade` 会拒绝将 `instance.config.infrastructure.tokenAudience.unscopedClientCredentials` 切换为 `enforce`。对已有服务重新运行 `dcctl bootstrap` 时同样如此。升级到 v1.18 期间请保留 `observe`。待所有 Pod 都运行新镜像后，保持版本和镜像仓库不变，再次运行 `dcctl upgrade`，通过 `--values` 启用强制检查。`--values` 文件会替换已记录的配置，请在其中保留您的其他设置。如果该设置是在 `dcctl` 之外启用的，不带 `--values` 的升级会被拒绝，而不会将其关闭。
