---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Shadow intent evaluation (Preview).** Reading intent status requires `intent:read`, including on mutation responses. Shadow reports count bulk changes only when the evaluation found them eligible, and show the start of retained journal coverage. A sustained evaluation backlog raises the `IntentReconcilerBacklogged` alert. During a rolling upgrade, `dcctl` asks you to retry when it reaches pods that serve intents but lack the Preview status, plans, or shadow report fields.

## es

- **Evaluación de intenciones en modo sombra (vista previa).** Para consultar el estado de una intención se requiere `intent:read`, también en las respuestas a mutaciones. Los informes del modo sombra cuentan solo los cambios masivos que la evaluación determinó que podían ejecutarse e indican desde cuándo se conserva el historial. Un retraso persistente en las evaluaciones activa la alerta `IntentReconcilerBacklogged`. Durante una actualización gradual, `dcctl` pide reintentar si los pods consultados ofrecen la API de intenciones sin los campos de vista previa de estado, planes o informes del modo sombra.

## zh-CN

- **影子模式意图评估（预览）。** 读取意图状态需要 `intent:read`，包括从变更操作的响应中读取。影子报告只统计评估确认符合执行条件的批量变更，并显示所保留日志的起始时间。评估持续积压时会触发 `IntentReconcilerBacklogged` 告警。滚动升级期间，如果 `dcctl` 访问的 Pod 支持意图 API 但缺少状态、计划或影子报告的预览字段，它会提示重试。
