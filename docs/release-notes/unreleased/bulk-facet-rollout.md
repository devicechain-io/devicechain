---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- If you deployed a prerelease build that supports `facets.set`, upgrade `dcctl` and complete the device-management rollout before planning or creating new facet bulk changes. Older writers can round LONG inputs, and older clients can trim facet keys before sending them. You can retry existing creates with their original tokens after the upgrade.

## es

- Si instalaste una compilación preliminar compatible con `facets.set`, actualiza `dcctl` y completa el despliegue de device-management antes de planificar o crear nuevos cambios masivos de facetas. Las versiones anteriores del servicio pueden redondear valores LONG y los clientes anteriores pueden recortar los espacios de las claves antes de enviarlas. Después de la actualización, puedes reintentar las solicitudes de creación existentes con sus tokens originales.

## zh-CN

- 如果已部署支持 `facets.set` 的预发布构建，请先升级 `dcctl` 并完成 device-management 滚动升级，再规划或创建新的批量分面变更。较早版本的服务可能会舍入 LONG 输入，较早版本的客户端可能会在发送前去掉分面键的首尾空白。升级后可以使用原始令牌重试已有的创建请求。
