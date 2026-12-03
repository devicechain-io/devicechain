---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Control admission journals.** Command enqueue, dispatch, campaign firing, and committed attribute writes record shadow decisions alongside the effect outcomes. Journals retain up to seven days of records and shed new evidence at the storage limit. A placer’s own batch and retry now record `WOULD_REFUSE` when their hold covers the command. Every tenant remains in shadow mode. Dispatch evidence is refreshed before dispatch when available. The floor alert identifies shards with missing or stale evidence. Attribute writes record an unknown decision when freshness cannot be verified at the time of the write.

## es

- **Registro de admisión de control.** La puesta en cola de comandos y la observación posterior a la confirmación de atributos registran las decisiones en modo sombra por separado del resultado real. Si una retención cubre un comando de un lote o reintento de quien la colocó, se registra `WOULD_REFUSE`. Todos los inquilinos siguen en modo sombra. La evidencia de los comandos se actualiza antes del envío cuando está disponible. La alerta identifica los grupos de base de datos con evidencia ausente o desactualizada. Las escrituras de atributos registran una decisión desconocida cuando no se puede verificar la vigencia de la evidencia en el momento de la escritura.

## zh-CN

- **控制准入日志。** 命令入队和属性提交后的观察会分别记录影子决策和实际结果。保留覆盖发起人自己的命令批次或重试时，也会记录 `WOULD_REFUSE`。所有租户继续使用影子模式。 系统会在命令分发前刷新可用的证据，并对证据缺失或过期的分片发出告警。无法验证写入时的证据时效性时，属性写入会记录为未知决策。
