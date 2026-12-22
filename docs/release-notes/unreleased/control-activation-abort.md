---
section: whats-new
---

## en

- **Control activation cancellation is unavailable in this build.** The admin GraphQL API adds `abortTenantControlActivation` for operators with `tenant:write`. The request takes the tenant, original `requestId`, `expectedIncarnation`, `expectedEpoch` and an audit reason for an activation that has yet to commit. This build refuses the request because the coordinator lacks connections to the services that own the activation.

## es

- **La cancelación de activaciones de control no está disponible en esta versión.** La API GraphQL de administración añade `abortTenantControlActivation` para los operadores con el permiso `tenant:write`. Para identificar una activación aún sin confirmar, la solicitud recibe el inquilino, el `requestId` original, `expectedIncarnation` y `expectedEpoch`, además de un motivo de auditoría. Esta versión rechaza la solicitud porque el coordinador no está conectado a los servicios responsables de la activación.

## zh-CN

- **此版本暂不支持取消控制激活。** 管理 GraphQL API 新增了 `abortTenantControlActivation`，供具有 `tenant:write` 权限的操作员使用。请求通过租户、原始 `requestId`、`expectedIncarnation` 和 `expectedEpoch` 指定尚未提交的激活，同时还需提供审计原因。由于协调器尚未接入负责激活的服务，此版本会拒绝该请求。
