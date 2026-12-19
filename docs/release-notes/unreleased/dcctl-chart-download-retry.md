---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **`dcctl` retries Helm chart downloads that fail because of network errors.** During install, upgrade or recovery, `dcctl` makes up to three attempts in total. It waits 5 seconds before the first retry and 15 seconds before the second. It retries only if every reported error is a chart download network failure. If retries run out, the error names the host and the number of attempts. To resume an interrupted install, run the same `dcctl install` command again.

## es

- **`dcctl` reintenta las descargas de charts de Helm que fallan por problemas de red.** Durante una instalación, una actualización o una recuperación, `dcctl` realiza hasta tres intentos en total. Espera 5 segundos antes del primer reintento y 15 antes del segundo. Solo reintenta si todos los errores se deben a fallos de red al descargar charts. Si se agotan los intentos, el mensaje indica el servidor y el número de intentos. Para continuar una instalación interrumpida, vuelve a ejecutar el mismo comando `dcctl install`.

## zh-CN

- **`dcctl` 会重试因网络故障而失败的 Helm Chart 下载。** 安装、升级或恢复时，`dcctl` 最多尝试三次，两次重试前分别等待 5 秒和 15 秒。只有所有报错都源于下载 Chart 时的网络故障，才会重试。如果重试后仍失败，错误信息会列出下载主机和尝试次数。要继续中断的安装，请重新运行原来的 `dcctl install` 命令。
