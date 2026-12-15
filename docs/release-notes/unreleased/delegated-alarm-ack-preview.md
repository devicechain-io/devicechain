---
section: before-upgrade
---

## en

- **Delegated alarm acknowledgement (Preview).** The device-management GraphQL schema adds operations to preview and submit a proposal for one customer, read your receipts, and review, approve or reject another person's proposal. Submission leaves alarms unchanged. Keep `DC_DELEGATED_ALARM_ACK_ENABLED=false` (the default) until all user-management and device-management replicas have upgraded. To opt in, set it to `true` on all user-management replicas, then grant `alarm:propose-delegated-ack` or `alarm:review-delegated-ack` explicitly on tenant-owned roles. Wildcards and service accounts cannot propose or review. Disabling the switch blocks review even for pending proposals.

## es

- **Reconocimiento delegado de alarmas (versión preliminar).** El esquema GraphQL de gestión de dispositivos incorpora operaciones para previsualizar y enviar una propuesta para un cliente, consultar tus comprobantes y revisar, aprobar o rechazar la propuesta de otra persona. El envío no modifica las alarmas. Mantén `DC_DELEGATED_ALARM_ACK_ENABLED=false` (valor predeterminado) hasta que se hayan actualizado todas las réplicas de user-management y device-management. Para activarlo, establece el valor en `true` en todas las réplicas de user-management y luego concede explícitamente `alarm:propose-delegated-ack` o `alarm:review-delegated-ack` en roles propios del inquilino. Ni los comodines ni las cuentas de servicio permiten proponer o revisar. Al desactivar la opción se bloquea la revisión incluso de las propuestas pendientes.

## zh-CN

- **委托确认告警（预览版）。** 设备管理服务的 GraphQL 架构新增了针对单个客户预览和提交提案、查看自己的回执以及审核、批准或拒绝他人提案的操作。提交提案不会改变告警状态。在 user-management 和 device-management 的所有副本完成升级前，请保持默认设置 `DC_DELEGATED_ALARM_ACK_ENABLED=false`。如需启用，请先在所有 user-management 副本上将其设为 `true`，再为租户自有角色显式授予 `alarm:propose-delegated-ack` 或 `alarm:review-delegated-ack` 权限。通配符和服务账号均不能用于提交或审核提案。关闭此开关后，即使是待审核的提案也无法继续审核。
