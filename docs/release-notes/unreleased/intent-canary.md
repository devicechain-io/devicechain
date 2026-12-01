---
section: whats-new
---

## en

- **Intent safety alert.** Device-management now exports `devicechain_devicemanagement_bulk_change_intent_initiated`, counting stored bulk changes with an `intent:` initiator across all tenants and dispatch states. The critical `BulkChangesIntentInitiated` alert fires immediately when any exist: intents only observe the desired record and must never create bulk changes. Follow the [alert runbook](https://docs.devicechain.io/deployment/alert-runbook#bulkchangesintentinitiated) to identify the intent and investigate.

## es

- **Alerta de seguridad de intents.** Device-management ahora exporta `devicechain_devicemanagement_bulk_change_intent_initiated`, que cuenta los cambios masivos almacenados con un iniciador `intent:` en todos los tenants y estados de ejecución. La alerta crítica `BulkChangesIntentInitiated` se activa inmediatamente si existe alguno: los intents solo observan el registro deseado y nunca deben crear cambios masivos. Siga la [guía de respuesta a alertas](https://docs.devicechain.io/deployment/alert-runbook#bulkchangesintentinitiated) para identificar el intent e investigar.

## zh-CN

- **意图安全告警。** Device-management 现在导出 `devicechain_devicemanagement_bulk_change_intent_initiated`，统计所有租户和调度状态下发起者以 `intent:` 开头的已存储批量变更。只要存在此类变更，严重告警 `BulkChangesIntentInitiated` 就会立即触发：意图仅观察期望记录，绝不能创建批量变更。请按照[告警操作手册](https://docs.devicechain.io/deployment/alert-runbook#bulkchangesintentinitiated)识别意图并展开调查。
