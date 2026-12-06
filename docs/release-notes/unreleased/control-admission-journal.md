---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Control admission journals.** Command enqueue, dispatch, campaign firing, and committed attribute writes record shadow decisions alongside the effect outcomes. Journals retain up to seven days of records and shed new evidence at the storage limit. A placer’s own batch and retry now record `WOULD_REFUSE` when their hold covers the command. Every tenant remains in shadow mode, so nothing is refused. Dispatch evidence is refreshed before dispatch when available. The floor alert identifies shards with missing or stale evidence. Attribute writes record an unknown decision when freshness cannot be verified at the time of the write.

## es

- **Registro de admisión de control.** La puesta en cola de comandos, el envío, el disparo de campañas y las escrituras de atributos confirmadas registran decisiones en modo sombra junto con el resultado real. Los registros se conservan hasta siete días y, al alcanzar el límite de almacenamiento, se dejan de registrar las nuevas evidencias. El lote y el reintento de quien colocó una retención ahora registran `WOULD_REFUSE` cuando esa retención cubre el comando. Todos los inquilinos siguen en modo sombra, por lo que no se rechaza nada. La evidencia de envío se actualiza antes del envío cuando está disponible. La alerta identifica los grupos de base de datos con evidencia ausente o desactualizada. Las escrituras de atributos registran una decisión desconocida cuando no se puede verificar la vigencia de la evidencia en el momento de la escritura.

## zh-CN

- **控制准入日志。** 命令入队、命令分发、活动触发以及已提交的属性写入，都会在实际结果之外记录影子决策。日志最多保留七天，达到存储上限后不再记录新的证据。发起保留的一方自己的命令批次和重试，在该保留覆盖命令时现在会记录 `WOULD_REFUSE`。所有租户继续使用影子模式，因此不会拒绝任何操作。可用时，系统会在命令分发前刷新分发证据，并对证据缺失或过期的分片发出告警。无法验证写入时的证据时效性时，属性写入会记录为未知决策。
