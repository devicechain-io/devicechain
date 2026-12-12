---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Rollout status for multi-platform images.** When `dcctl` pins an area image to an index, the operator now recognizes the running version whether the runtime reports the index digest or the platform manifest digest that index lists for the node's own OS and architecture. An unrelated digest, a manifest for another platform, or no runtime image ID keeps the upgrade in progress. To read each node's platform, the operator's ClusterRole gains `get` on `nodes`.

## es

- **Estado del despliegue de imágenes multiplataforma.** Cuando `dcctl` fija la imagen de un área a un índice, el operador reconoce la versión en ejecución tanto si el entorno de ejecución informa del resumen del índice como si informa del resumen del manifiesto que ese índice indica para el sistema operativo y la arquitectura del propio nodo. Un resumen ajeno, el manifiesto de otra plataforma o la ausencia del ID de imagen del entorno de ejecución mantienen la actualización en curso. Para leer la plataforma de cada nodo, el ClusterRole del operador obtiene `get` sobre `nodes`.

## zh-CN

- **多平台镜像的发布状态。** 当 `dcctl` 将功能区镜像固定到某一索引时，无论容器运行时报告的是该索引的摘要，还是该索引为节点自身操作系统和架构列出的平台清单摘要，Operator 都能识别正在运行的版本。如果摘要无关、属于其他平台的清单，或运行时未报告镜像 ID，升级将保持进行中状态。为读取各节点的平台，Operator 的 ClusterRole 新增对 `nodes` 的 `get` 权限。
