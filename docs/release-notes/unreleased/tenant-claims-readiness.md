---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Tenant claims readiness query (advisory).** `tenantControlAdmissionReadiness` on the admin GraphQL API, with `tenant:read`, reports per tenant the blockers that would stop claims from being enforced: old writers, missing observations, stale policy or dispatch evidence, and database guards. It is a read-only advisory. The writer census it depends on is not enabled in v1.16, because the chart supplies no credential for it, so every tenant reports `WRITER_INVENTORY_UNAVAILABLE` for device-management and command-delivery and the query cannot identify old writers. Do not wait for it to clear. Claims continue to run in SHADOW throughout v1.16, including when a hold would have refused a command or shared-attribute write.

## es

- **Consulta de preparación de las reservas de control por inquilino (informativa).** `tenantControlAdmissionReadiness`, en la API GraphQL de administración y con `tenant:read`, informa por inquilino de los bloqueos que impedirían aplicar las reservas: procesos de escritura antiguos, observaciones ausentes, evidencias obsoletas de política o envío y protecciones de la base de datos. Es una consulta de solo lectura con carácter informativo. El censo de procesos de escritura del que depende no está habilitado en v1.16, porque el chart no proporciona credencial para él; por eso cada inquilino informa `WRITER_INVENTORY_UNAVAILABLE` para device-management y command-delivery y la consulta no puede identificar procesos de escritura antiguos. No espere a que desaparezca. Las reservas siguen en modo SHADOW durante toda la versión v1.16, incluso cuando un bloqueo habría rechazado un comando o una escritura de atributos compartidos.

## zh-CN

- **租户控制声明就绪查询（仅供参考）。** 管理 GraphQL API 上的 `tenantControlAdmissionReadiness`（需要 `tenant:read`）按租户报告会阻止声明生效的阻塞项：旧版写入进程、缺失观测、过期的策略或命令分发证据，以及数据库防护。它是只读的参考信息。其依赖的写入进程清点在 v1.16 中未启用，因为 chart 未提供所需凭据，所以每个租户都会针对 device-management 和 command-delivery 报告 `WRITER_INVENTORY_UNAVAILABLE`，查询无法识别旧版写入进程。请不要等待该项消失。整个 v1.16 版本均以 SHADOW 模式运行，包括控制保留本会拒绝命令或共享属性写入的情况。
