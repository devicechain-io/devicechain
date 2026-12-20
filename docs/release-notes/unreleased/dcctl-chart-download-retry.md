---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **`dcctl` retries chart downloads after network failures.** During install, upgrade or recovery, it retries only when every reported error is a chart download network failure.
  - The ten-minute retry window allows up to three attempts, with waits of 5 and 15 seconds. Before applying again, `dcctl` checks that the cluster identity still matches and that it still holds the cluster lease. If retries run out, the error names the host and number of attempts. Rerun the same `dcctl install` command to resume an interrupted install.

## es

- **`dcctl` reintenta las descargas de charts tras fallos de red.** Al instalar, actualizar o recuperar, solo reintenta si todos los errores notificados se deben a fallos de red al descargar el chart.
  - El plazo de diez minutos permite hasta tres intentos, con esperas de 5 y 15 segundos. Antes de volver a aplicar los cambios, `dcctl` verifica que la identidad del clúster siga siendo la misma y que aún conserve la concesión del clúster. Si se agotan los reintentos, el error indica el servidor y el número de intentos. Vuelve a ejecutar el mismo comando `dcctl install` para reanudar una instalación interrumpida.

## zh-CN

- **`dcctl` 会在网络故障后重试下载 Chart。** 安装、升级或恢复时，只有报告的所有错误均为 Chart 下载网络故障时才会重试。
  - 在十分钟的重试窗口内最多尝试三次，两次重试前分别等待 5 秒和 15 秒。重新应用前，`dcctl` 会确认集群身份未改变且仍持有集群租约。重试耗尽时，错误会列出主机及尝试次数。安装中断后，重新运行同一条 `dcctl install` 命令即可继续。
