---
section: whats-new
---

## en

- **`bulk_change_reconciler_lag_measurable`.** A new device-management gauge, 1 when a pod can measure the bulk change reconciler lag and 0 when tenant sharding is on, where that measurement is not taken. While every pod reads 0, `BulkChangesSettlementLagging` watches only the settlement deadline instead of firing for as long as sharding stays on. Nothing changes on an instance without sharding.

## es

- **`bulk_change_reconciler_lag_measurable`.** Un nuevo indicador de device-management: 1 cuando un pod puede medir el retraso del reconciliador de los cambios masivos y 0 cuando el particionado de inquilinos está activado, donde esa medición no se toma. Mientras todos los pods leen 0, `BulkChangesSettlementLagging` vigila solo el plazo de liquidación en lugar de dispararse mientras siga activado el particionado. En una instancia sin particionado no cambia nada.

## zh-CN

- **`bulk_change_reconciler_lag_measurable`。** device-management 新增的仪表：Pod 能够测量批量变更协调器延迟时为 1，租户分片启用时（此时不进行该测量）为 0。所有 Pod 都读数为 0 时，`BulkChangesSettlementLagging` 只关注结算期限，而不会在分片启用期间一直触发。未启用分片的实例没有任何变化。
