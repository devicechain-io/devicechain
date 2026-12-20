---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Preview fleet provider install dry run.** Use `dcctl fleet-manager provider install --dry-run` to check the provider plan and management cluster and render the staged Helm release without writing to the cluster or disk. A credential helper in your kubeconfig can still write its own cache. Observer upgrades refuse to discard enabled provider settings.

## es

- **Simulación de la instalación del proveedor de flota en vista previa.** Usa `dcctl fleet-manager provider install --dry-run` para comprobar el plan del proveedor y el clúster de gestión y renderizar las fases de Helm sin escribir en el clúster ni en el disco. Un asistente de credenciales de tu kubeconfig sí puede escribir en su propia caché. Las actualizaciones del observador se rechazan si eliminarían una configuración activa del proveedor.

## zh-CN

- **舰队提供程序安装演练（预览）。** 使用 `dcctl fleet-manager provider install --dry-run` 检查提供程序计划和管理集群，并在内存中渲染各阶段的 Helm 发布。演练不会写入集群或磁盘，但 kubeconfig 中配置的凭据助手仍可能写入自己的缓存。若升级观察器会丢弃已启用的提供程序设置，该升级将被拒绝。
