---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Offline fleet provider installation (Preview).** Use `dcctl fleet-manager provider install --dry-run` to check the plan and cluster and render the Helm phases without changes. Kubeconfig credential helpers can still write their own cache. Omit `--dry-run` to prepare the databases and trust Secrets and verify adoption isolation. Retry with the same request and escrow. This step deploys no workloads or public route. Sign-in remains unavailable. Observer upgrades refuse to discard enabled provider settings.

## es

- **Instalación sin conexión del proveedor de flota (vista previa).** Usa `dcctl fleet-manager provider install --dry-run` para comprobar el plan y el clúster y renderizar las fases de Helm sin hacer cambios. Los asistentes de credenciales de kubeconfig pueden escribir en su propia caché. Omite `--dry-run` para preparar las bases de datos y los Secrets de confianza y verificar el aislamiento de la adopción. Reintenta con la misma solicitud y el mismo archivo de custodia. Este paso no despliega cargas de trabajo ni publica rutas. El inicio de sesión sigue sin estar disponible. Las actualizaciones del observador se rechazan si eliminarían una configuración activa del proveedor.

## zh-CN

- **舰队提供程序离线安装（预览）。** 使用 `dcctl fleet-manager provider install --dry-run` 检查计划和集群并渲染各个 Helm 阶段，不做任何更改。kubeconfig 中配置的凭据助手仍可能写入自己的缓存。省略 `--dry-run` 即可准备数据库和信任 Secret，并验证接管隔离。重试时请使用相同的请求 ID 和密钥托管文件。此步骤不会部署工作负载或发布公共路由，仍无法登录。若升级观察器会丢弃已启用的提供程序设置，该升级将被拒绝。
