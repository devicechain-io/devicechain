---
section: whats-new
---

## en

- **Assistant alarm acknowledgement (Preview).** The user-management mutation `proposeAssistantAlarmAck` is off by default. Preview one acknowledgement with `dryRun: true`, then submit for approval with `dryRun: false`, the same `requestId` and the reviewed digest in `expectedDigest`. After `OUTCOME_UNKNOWN` or a lost reply, repeat the same submission to recover the receipt.
- **Propose acknowledging an alarm from an answer (Preview, off).** An active alarm in an answer of the console assistant can be proposed for acknowledgement. It only proposes: another person approves it under **Approvals**, never the person who proposed it. The OAuth client ID `devicechain-console-assistant` is now reserved, so if you registered a client with that ID, register it under a different ID, update its callers and remove the old registration before upgrading. Set `consoleAssistantProposalsPreview.enabled` in an upgrade of its own, only after every user-management and device-management pod runs this release. Until then the assistant answers as before.

## es

- **Reconocimiento de alarmas del asistente (Preview).** La mutación `proposeAssistantAlarmAck` de user-management está desactivada por defecto. Revisa el reconocimiento de una alarma con `dryRun: true`. Para solicitar la aprobación, usa `dryRun: false` con el mismo `requestId` y pasa el resumen revisado en `expectedDigest`. Si recibes `OUTCOME_UNKNOWN` o se pierde la respuesta, repite el envío con los mismos datos para recuperar el comprobante.
- **Proponer reconocer una alarma desde una respuesta (vista previa, desactivado).** Una alarma activa de una respuesta del asistente de la consola se puede proponer para su reconocimiento. Solo es una propuesta: la aprueba otra persona en **Aprobaciones**, nunca quien la propuso. El ID de cliente OAuth `devicechain-console-assistant` queda reservado, así que si registraste un cliente con ese ID, regístralo con otro ID, actualiza las aplicaciones que lo usan y elimina el registro anterior antes de actualizar. Configura `consoleAssistantProposalsPreview.enabled` en una actualización independiente, solo cuando todos los pods de user-management y device-management ejecuten esta versión. Hasta entonces, el asistente responde como antes.

## zh-CN

- **助手告警确认（Preview）。** user-management 的 `proposeAssistantAlarmAck` 变更操作默认关闭。使用 `dryRun: true` 预览单个告警的确认请求。要提交审批，请使用 `dryRun: false`，沿用原来的 `requestId`，并将预览返回的摘要填入 `expectedDigest`。如果收到 `OUTCOME_UNKNOWN` 或响应丢失，请使用相同的参数再次提交，取回回执。
- **从回答中提议确认告警（预览，默认关闭）。** 可以针对控制台助手回答中的活动告警提议确认。这只是一项提议：须由另一人在**审批**中批准，提议者本人不能批准。OAuth 客户端 ID `devicechain-console-assistant` 现已保留，如果你自行注册了使用该 ID 的客户端，请在升级前改用其他 ID 重新注册，更新调用方并删除旧注册。请仅在所有 user-management 和 device-management Pod 都运行此版本后，通过一次独立升级设置 `consoleAssistantProposalsPreview.enabled`。在此之前，助手照常回答问题。
