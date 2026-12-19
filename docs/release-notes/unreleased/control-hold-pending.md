---
section: whats-new
---

## en

- **Preview: pending control holds.** Device management adds the `pendingControlHold` query, the `cancelPendingControlHold` mutation and an optional `requestId` on `placeControlHold`. They prepare for holds that wait until commands already being sent have finished. This release enforces no hold, so the query returns nothing and a placed hold still takes effect as a record at once.

## es

- **Vista previa: retenciones de control pendientes.** La gestión de dispositivos añade la consulta `pendingControlHold`, la mutación `cancelPendingControlHold` y un `requestId` opcional en `placeControlHold`. Preparan las retenciones que esperan a que terminen los comandos que ya se están enviando. Esta versión no aplica ninguna retención, por lo que la consulta no devuelve nada y una retención nueva se sigue registrando de inmediato.

## zh-CN

- **预览：待处理的控制保持。** 设备管理新增 `pendingControlHold` 查询、`cancelPendingControlHold` 变更操作，并为 `placeControlHold` 增加可选的 `requestId`。它们为日后的控制保持做准备：保持会等待正在发送的命令结束后再生效。本版本不强制执行任何保持，因此该查询不返回任何内容，新建的保持仍会立即记录。
