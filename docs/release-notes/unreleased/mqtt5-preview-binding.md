---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

If you ran the MQTT 5 Preview with an earlier build, drain its QoS 1 queues before upgrading. The handoff worker discards records whose tenant incarnation it cannot verify, including records queued by earlier builds without an incarnation stamp. The Preview requires access to user-management to verify tenant identity. Allow an additional 32 MiB of JetStream storage per broker replica for pending handoff decisions.

## es

Si utilizaste MQTT 5 Preview con una compilación anterior, vacía sus colas de QoS 1 antes de actualizar. El proceso de entrega descarta los registros cuya versión del tenant no puede verificar, incluidos los que una compilación anterior encoló sin ese identificador. La vista previa requiere acceso a user-management para verificar la identidad del tenant. Reserva 32 MiB adicionales de almacenamiento de JetStream por réplica del broker para las decisiones de entrega pendientes.

## zh-CN

如果曾在较早的版本中启用 MQTT 5 预览版，请在升级前排空其 QoS 1 队列。交接工作进程会丢弃无法验证租户代次的记录，包括较早版本入队时未标记租户代次的记录。预览版需要访问 user-management 来验证租户身份。请为每个代理副本额外预留 32 MiB JetStream 存储空间，以保存待完成的交接决定。
