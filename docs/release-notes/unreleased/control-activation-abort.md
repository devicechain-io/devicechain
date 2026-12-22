---
section: whats-new
---

## en

- **Cancel a pending control activation.** The admin GraphQL API adds `abortTenantControlActivation` for operators with `tenant:write`. The request identifies an uncommitted activation by tenant, original `requestId`, `expectedIncarnation` and `expectedEpoch`, and records an audit reason. Cancellation that needs the owning services is unavailable in this build.

## es

- **Cancelar una activación de control pendiente.** La API GraphQL de administración añade `abortTenantControlActivation` para operadores con `tenant:write`. La solicitud identifica una activación sin confirmar por inquilino, `requestId` original, `expectedIncarnation` y `expectedEpoch`, y registra un motivo de auditoría. La cancelación que necesita los servicios responsables no está disponible en esta versión.

## zh-CN

- **取消待处理的控制激活。** 管理 GraphQL API 新增了 `abortTenantControlActivation`，供具有 `tenant:write` 权限的操作员使用。请求通过租户、原始 `requestId`、`expectedIncarnation` 和 `expectedEpoch` 标识尚未提交的激活，并记录审计原因。此版本无法执行需要负责服务参与的取消操作。
