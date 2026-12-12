---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Rollout status for multi-platform images.** When `dcctl` pins an area image to an index, the operator now recognizes the running version whether the runtime reports the index digest or a platform manifest digest verified against that index. An unrelated digest keeps the upgrade in progress.

## es

- **Estado del despliegue de imágenes multiplataforma.** Cuando `dcctl` fija la imagen de un área a un índice, el operador reconoce la versión en ejecución tanto si el entorno de ejecución informa del resumen del índice como si informa del resumen de un manifiesto de plataforma verificado con ese índice. Si el resumen no corresponde al índice ni a sus manifiestos, la actualización sigue en curso.

## zh-CN

- **多平台镜像的发布状态。** 当 `dcctl` 将功能区镜像固定到某一索引时，无论容器运行时报告的是该索引的摘要，还是经该索引验证的平台清单摘要，Operator 都能识别正在运行的版本。如果摘要与两者均不匹配，升级将保持进行中状态。
