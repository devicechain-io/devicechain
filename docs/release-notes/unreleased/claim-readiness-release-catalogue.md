---
section: whats-new
---

## en

- **Release images for the database write check.** The check is off by default. For installations that already run it, `dcctl` supplies a verified image list when it deploys the images from its own release. A change to that list rolls the identity service. Local builds, custom registries or tags, and upgrades that keep older image pins do not supply a list.

## es

- **Imágenes de la versión para la comprobación de escrituras.** La comprobación está desactivada de forma predeterminada. En las instalaciones que ya la usan, `dcctl` facilita una lista de imágenes verificadas cuando despliega las imágenes de su propia versión. Si cambia la lista, el servicio de identidad se actualiza de forma gradual. Las compilaciones locales, los registros o etiquetas personalizados y las actualizaciones que conservan imágenes fijadas a una versión anterior no aportan esa lista.

## zh-CN

- **数据库写入检查所用的发布镜像。** 此项检查默认关闭。对于已经运行这项检查的实例，`dcctl` 在部署与自身版本配套的镜像时，会提供经过验证的镜像清单。清单变更会触发身份服务的滚动更新。使用本地构建、自定义镜像仓库或标签，或在升级时保留旧版本的固定镜像，都不会提供这份清单。
