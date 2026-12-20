---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Fleet provider console (Preview).** For a provider managed directly with Helm, keep using [`helm upgrade` with your provider values file](https://docs.devicechain.io/deployment/fleet-manager#rerun). For a console installed by dcctl, use v2.0 dcctl. A v1.18 uninstall can remove workloads and Helm history while leaving routes, databases, signing keys and Secrets in place. Keep the `fleet-provider-lifecycle` and `fleet-provider-reservation` ConfigMaps. Retry with the original request, plan and escrow. A live retry withdraws acknowledged routes from interrupted publication before preflight. For complete removal follow the [provider guide](https://github.com/devicechain-io/devicechain/blob/main/backend/cli/bootstrap/provider-identity.md#remove-a-provider).

## es

- **Consola del proveedor de flota (vista previa).** Si gestionas el proveedor directamente con Helm, sigue usando [`helm upgrade` con tu archivo de valores del proveedor](https://docs.devicechain.io/es/deployment/fleet-manager#rerun). Para una consola instalada con dcctl, usa dcctl v2.0. La desinstalación con v1.18 puede eliminar las cargas de trabajo y el historial de Helm sin borrar las rutas, las bases de datos, las claves de firma ni los Secrets. Conserva los ConfigMaps `fleet-provider-lifecycle` y `fleet-provider-reservation`. Reintenta con la solicitud, el plan y el archivo de custodia originales. Si la publicación se interrumpió, el reintento sin `--dry-run` retira las rutas confirmadas antes de las comprobaciones previas. Para eliminar el proveedor por completo, sigue la [guía del proveedor](https://github.com/devicechain-io/devicechain/blob/main/backend/cli/bootstrap/provider-identity.md#remove-a-provider).

## zh-CN

- **集群提供商控制台（预览版）。** 如果直接通过 Helm 管理提供商，请继续[通过 `helm upgrade` 和提供商的值文件进行升级](https://docs.devicechain.io/zh-CN/deployment/fleet-manager#rerun)。对于使用 dcctl 安装的控制台，请使用 v2.0 版 dcctl。使用 v1.18 卸载可能会删除工作负载和 Helm 历史记录，但会保留路由、数据库、签名密钥和 Secret。请保留 `fleet-provider-lifecycle` 和 `fleet-provider-reservation` 两个 ConfigMap。重试时请使用原始请求、计划和密钥托管文件。如果发布中断，不带 `--dry-run` 的重试会在预检前撤下已确认的路由。如需彻底移除提供商，请参阅[提供商指南](https://github.com/devicechain-io/devicechain/blob/main/backend/cli/bootstrap/provider-identity.md#remove-a-provider)。
