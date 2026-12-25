---
section: whats-new
---

## en

- **Bulk change diagnostics.** The Console shows each line's last retryable error time when available. The GraphQL API exposes it as `BulkChangeLine.lastErrorAt` and retains it after the line posts. It labels an error as recovered after the line posts and keeps retry history visible on refused, skipped, and cancelled lines. The pacing status explains why posting waits for permits.

## es

- **Diagnóstico de cambios masivos.** La consola muestra la hora del último error que permitió un reintento en cada línea, si está disponible. La API GraphQL expone ese dato como `BulkChangeLine.lastErrorAt` y lo conserva después de enviar la línea. Marca el error como superado cuando la línea se envía y conserva el historial de reintentos de las líneas rechazadas, omitidas y canceladas. El estado de control del ritmo explica por qué el envío espera permisos.

## zh-CN

- **批量变更诊断。** 控制台会在有记录时显示每行最近一次可重试错误的发生时间。GraphQL API 通过 `BulkChangeLine.lastErrorAt` 提供该时间，并在该行下发后继续保留。行成功下发后，错误标为已恢复。被拒绝、跳过和取消的行仍会显示重试历史。速率控制状态会说明等待下发额度的原因。
