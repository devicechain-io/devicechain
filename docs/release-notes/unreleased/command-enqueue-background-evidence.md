---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Lower command enqueue latency for tenants that have never held a control claim.** Command delivery refreshes a current claim-evidence cache entry in the background, so enqueues can keep using evidence up to two seconds old while the refresh runs.

## es

- **Menor latencia al encolar comandos para tenants que nunca han tenido una reclamación de control.** La entrega de comandos actualiza en segundo plano las entradas vigentes de la caché de evidencia de control. Mientras dura la actualización, los comandos pueden seguir usando evidencia de hasta dos segundos de antigüedad.

## zh-CN

- **降低从未持有控制声明的租户的命令入队延迟。** 命令交付服务在后台刷新仍然有效的控制声明证据缓存。刷新期间，命令入队仍可使用生成时间不超过两秒的证据。
