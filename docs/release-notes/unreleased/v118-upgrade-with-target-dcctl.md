---
section: before-upgrade
---

## en

- **Upgrade with v1.18's own `dcctl`.** Download the `dcctl` of the v1.18 release you are moving to, run `dcctl install` with it, then run `dcctl upgrade <provider> <instance> --version <tag>`. A v1.17 `dcctl` refuses the newer target. To verify the release, run `hack/verify-release-signatures.sh` from the same tag: the script shipped with v1.17 checks only one chart, and v1.18 publishes two. See [Verifying releases](./verifying-releases.md).

## es

- **Actualiza con el `dcctl` propio de v1.18.** Descarga el `dcctl` de la versión v1.18 a la que vas a pasar, ejecuta `dcctl install` con él y después `dcctl upgrade <proveedor> <instancia> --version <etiqueta>`. Un `dcctl` de v1.17 rechaza el destino más reciente. Para verificar la versión, ejecuta `hack/verify-release-signatures.sh` de la misma etiqueta: el script que se distribuyó con v1.17 comprueba un solo chart, y v1.18 publica dos. Consulta [Verificar las versiones](./verifying-releases.md).

## zh-CN

- **使用 v1.18 自带的 `dcctl` 升级。** 下载您要升级到的 v1.18 版本的 `dcctl`，用它运行 `dcctl install`，然后运行 `dcctl upgrade <provider> <instance> --version <tag>`。v1.17 的 `dcctl` 会拒绝较新的目标版本。要验证该版本，请运行同一标签中的 `hack/verify-release-signatures.sh`：v1.17 附带的脚本只检查一个 chart，而 v1.18 发布了两个。参见[验证发布版本](./verifying-releases.md)。
