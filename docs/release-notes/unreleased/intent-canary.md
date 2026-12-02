---
section: whats-new
---

## en

- **Intent safety alert.** Device-management now exports `devicechain_devicemanagement_bulk_change_intent_initiated`, counting stored bulk changes with an `intent:` initiator across all tenants and dispatch states. The critical `BulkChangesIntentInitiated` alert fires immediately when any exist: in this release intents are declarations and nothing actuates, so an intent must never create a bulk change, and any that exists means something is wrong. Follow the [alert runbook](https://docs.devicechain.io/deployment/alert-runbook#bulkchangesintentinitiated) to identify the intent and investigate.

## es

- **Alerta de seguridad de intents.** Device-management ahora exporta `devicechain_devicemanagement_bulk_change_intent_initiated`, que cuenta los cambios masivos almacenados con un iniciador `intent:` en todos los tenants y estados de ejecución. La alerta crítica `BulkChangesIntentInitiated` se activa inmediatamente si existe alguno: en esta versión los intents son declaraciones y nada se ejecuta a partir de ellos, por lo que un intent nunca debe crear un cambio masivo y, si existe alguno, algo va mal. Siga la [guía de respuesta a alertas](https://docs.devicechain.io/deployment/alert-runbook#bulkchangesintentinitiated) para identificar el intent e investigar.

## zh-CN

- **意图安全告警。** Device-management 现在导出 `devicechain_devicemanagement_bulk_change_intent_initiated`，统计所有租户和调度状态下发起者以 `intent:` 开头的已存储批量变更。只要存在此类变更，严重告警 `BulkChangesIntentInitiated` 就会立即触发：在此版本中意图只是声明，不会触发任何执行，因此意图绝不能创建批量变更，出现此类变更即说明存在异常。请按照[告警操作手册](https://docs.devicechain.io/deployment/alert-runbook#bulkchangesintentinitiated)识别意图并展开调查。
