---
section: whats-new
---

## en

- **`propose_alarm_action` now refuses an incomplete outcome instead of reporting success.** When the platform's answer to an alarm proposal is missing, has no status or verdict, or reports a stored proposal (pending approval or already existing) without returning that proposal, the MCP tool now refuses the call, as `propose_command` already did, and records no platform decision for it. Previously it reported success and recorded an approval. Agents need no change; a complete answer behaves exactly as before.

## es

- **`propose_alarm_action` ahora rechaza un resultado incompleto en lugar de informar éxito.** Cuando la respuesta de la plataforma a una propuesta de alarma falta, no incluye estado o veredicto, o indica una propuesta almacenada (pendiente de aprobación o ya existente) sin devolver esa propuesta, la herramienta MCP rechaza la llamada, como ya hacía `propose_command`, y no registra ninguna decisión de la plataforma. Antes informaba éxito y registraba una aprobación. Los agentes no necesitan cambios; una respuesta completa se comporta exactamente igual que antes.

## zh-CN

- **`propose_alarm_action` 现在会拒绝不完整的结果，而不是报告成功。** 当平台对告警提案的答复缺失、没有状态或裁决，或者报告了已存储的提案（待审批或已存在）却没有返回该提案时，该 MCP 工具现在会拒绝此次调用（与 `propose_command` 此前的行为一致），并且不记录任何平台决定。此前它会报告成功并记录一次批准。代理无需改动；完整的答复行为与之前完全相同。
