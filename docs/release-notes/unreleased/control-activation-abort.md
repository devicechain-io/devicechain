---
section: whats-new
---

## en

- **Cancel a pending control activation.** The admin GraphQL API adds `abortTenantControlActivation` for operators with `tenant:write`. This build refuses cancellation until both owning services support it. A committed activation cannot be cancelled.

## es

- **Cancelar una activación de control pendiente.** La API GraphQL de administración añade `abortTenantControlActivation` para operadores con `tenant:write`. Esta compilación rechaza la cancelación hasta que ambos servicios responsables la admitan. Una activación ya confirmada no se puede cancelar.

## zh-CN

- **取消待处理的控制激活。** 管理 GraphQL API 新增了 `abortTenantControlActivation`，供具有 `tenant:write` 权限的操作员使用。在两个负责的服务均支持取消之前，此构建会拒绝取消请求。已提交的激活无法取消。
