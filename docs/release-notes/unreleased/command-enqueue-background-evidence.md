---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Lower command enqueue latency for tenants that have never held a control claim.** Command delivery limits background refreshes and can reuse evidence for up to two seconds from the time it was requested. On expiry, an enqueue with time to spare asks device-management for current evidence. If no answer is available within that time, the evidence fields are left empty. Operators can monitor refresh attempts, outcomes, in-flight requests, and cache expiry.

## es

- **Menor latencia al encolar comandos para inquilinos que nunca han tenido una reclamación de control.** La entrega de comandos limita las actualizaciones en segundo plano y puede reutilizar la evidencia durante un máximo de dos segundos desde que se solicitó. Tras el vencimiento, si queda tiempo al encolar un comando, se solicita evidencia actual a la gestión de dispositivos. Si no llega una respuesta dentro de ese plazo, los campos de evidencia quedan vacíos. Los operadores pueden supervisar los intentos de actualización, sus resultados, las solicitudes en curso y el vencimiento de la caché.

## zh-CN

- **降低从未持有控制声明的租户的命令入队延迟。** 命令交付服务限制后台刷新，并可从发送请求时起最多复用证据两秒。证据过期后，如果命令入队还有可用时间，服务会向设备管理服务查询当前证据。如果在限时内无法获得回答，证据字段保持为空。运维人员可以监控刷新尝试次数、刷新结果、进行中的请求和缓存过期情况。
