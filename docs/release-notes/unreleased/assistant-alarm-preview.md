---
section: whats-new
---

## en

- **Assistant alarm acknowledgement (Preview).** The user-management mutation `proposeAssistantAlarmAck` is off by default. Preview one acknowledgement with `dryRun: true`, then submit for approval with `dryRun: false`, the same `requestId` and the reviewed digest in `expectedDigest`. After `OUTCOME_UNKNOWN` or a lost reply, repeat the same submission to recover the receipt.

## es

- **Reconocimiento de alarmas del asistente (Preview).** La mutación `proposeAssistantAlarmAck` de user-management está desactivada por defecto. Revisa el reconocimiento de una alarma con `dryRun: true`. Para solicitar la aprobación, usa `dryRun: false` con el mismo `requestId` y pasa el resumen revisado en `expectedDigest`. Si recibes `OUTCOME_UNKNOWN` o se pierde la respuesta, repite el envío con los mismos datos para recuperar el comprobante.

## zh-CN

- **助手告警确认（Preview）。** user-management 的 `proposeAssistantAlarmAck` 变更操作默认关闭。使用 `dryRun: true` 预览单个告警的确认请求。要提交审批，请使用 `dryRun: false`，沿用原来的 `requestId`，并将预览返回的摘要填入 `expectedDigest`。如果收到 `OUTCOME_UNKNOWN` 或响应丢失，请使用相同的参数再次提交，取回回执。
