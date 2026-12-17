---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Safer retries for `dcctl install` and `dcctl upgrade`.** Install now stops if a DeviceChain Helm release is pending and explains how to recover forward. Upgrade checks again under the cluster lock before writing local infrastructure files. A dry run plans in a temporary directory. If planning fails, the message identifies files that may have changed and reports whether the saved plan was removed.

## es

- **Reintentos más seguros con `dcctl install` y `dcctl upgrade`.** La instalación se detiene si hay una versión de Helm de DeviceChain pendiente y explica cómo continuar sin revertirla. La actualización vuelve a comprobarlo con el bloqueo del clúster antes de escribir los archivos locales de infraestructura. La simulación genera el plan en un directorio temporal. Si la planificación falla, el mensaje indica qué archivos podrían haber cambiado y si se eliminó el plan guardado.

## zh-CN

- **更安全地重试 `dcctl install` 和 `dcctl upgrade`。** 如果 DeviceChain 的 Helm 发布处于待处理状态，安装会停止并说明如何向前恢复。升级会在获得集群锁后再次检查，然后才写入本地基础设施文件。试运行会在临时目录中生成计划。如果规划失败，提示会指出哪些文件可能已更改，并说明是否已删除保存的计划。
