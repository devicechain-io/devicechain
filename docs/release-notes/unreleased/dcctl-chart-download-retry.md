---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **`dcctl` repeats a Helm chart download that failed on the network.** A short outage at a chart host, such as `github.com`, used to stop an install, an upgrade or a recovery bootstrap partway through. `dcctl` now repeats the OpenTofu apply up to three times, waiting 5 and then 15 seconds and printing one line per repeat that names the host, but only when every error in the output is a chart download failing on the network. A checksum, certificate, template, cluster or permission error is never repeated. If the download still fails, the error names the host and the number of attempts. For `dcctl install` it also says that running the same command again continues where the install stopped. For a recovery bootstrap it names the step that failed, and for an upgrade it says nothing more.

## es

- **`dcctl` repite una descarga de un chart de Helm que falló por la red.** Una caída breve en un host de charts, como `github.com`, solía detener a medias una instalación, una actualización o un bootstrap de recuperación. Ahora `dcctl` repite el apply de OpenTofu hasta tres veces, con esperas de 5 y de 15 segundos y una línea por cada repetición que nombra el host, pero solo cuando todos los errores de la salida son una descarga de chart que falla por la red. Un error de suma de verificación, de certificado, de plantilla, del clúster o de permisos nunca se repite. Si la descarga sigue fallando, el error nombra el host y el número de intentos. En `dcctl install` además indica que ejecutar el mismo comando de nuevo continúa donde se detuvo la instalación. En un bootstrap de recuperación nombra el paso que falló, y en una actualización no añade nada más.

## zh-CN

- **`dcctl` 会重试因网络失败的 Helm chart 下载。** 以前，`github.com` 等 chart 主机出现短暂故障，就会让安装、升级或恢复引导中途停止。现在 `dcctl` 最多重复执行三次 OpenTofu apply，分别等待 5 秒和 15 秒，每次重试打印一行并写明主机，但仅当输出中的每一个错误都是因网络失败的 chart 下载时才会重试。校验和、证书、模板、集群或权限方面的错误绝不会重试。如果下载仍然失败，错误信息会写明主机和尝试次数。对于 `dcctl install`，还会说明再次运行同一条命令会从安装中断处继续；对于恢复引导，会写明失败的步骤；对于升级，不再多说。
