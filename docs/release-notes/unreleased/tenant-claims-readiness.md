---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: before-upgrade
---

## en

- **Tenant claims readiness.** Use `tenantControlAdmissionReadiness` on the admin GraphQL API with `tenant:read` to check each tenant during the rolling upgrade. Resolve blockers for old writers, missing observations, stale policy or dispatch evidence, and database guards. Claims continue to run in SHADOW throughout v1.16, including when a hold would have refused a command or shared-attribute write.

## es

- **Preparación de las reservas de control por inquilino.** Usa `tenantControlAdmissionReadiness` en la API GraphQL de administración con `tenant:read` para comprobar cada inquilino durante la actualización gradual. Resuelve los bloqueos por procesos de escritura antiguos, observaciones ausentes, evidencias obsoletas de política o envío y protecciones de la base de datos. Las reservas siguen en modo SHADOW durante toda la versión v1.16, incluso cuando un bloqueo habría rechazado un comando o una escritura de atributos compartidos.

## zh-CN

- **租户控制声明就绪检查。** 在滚动升级期间，使用具有 `tenant:read` 权限的管理 GraphQL API 调用 `tenantControlAdmissionReadiness`，逐个检查租户。解决旧版写入进程、缺失观测、过期的策略或命令分发证据，以及数据库防护引起的阻塞。整个 v1.16 版本均以 SHADOW 模式运行，包括控制保留本会拒绝命令或共享属性写入的情况。
