---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Command control evidence.** Enqueue requests with a deadline reserve that time for enqueuing. When evidence requires a fresh lookup, the journal records `BUDGET_EXHAUSTED`. Campaign recovery preserves the decision and writer recorded when the batch was created.

## es

- **Evidencia de control de comandos.** Las solicitudes con un plazo reservan ese tiempo para poner los comandos en cola. Si hace falta una nueva consulta de evidencia, el diario registra `BUDGET_EXHAUSTED`. La recuperación de campañas conserva la decisión y el autor registrados al crear el lote.

## zh-CN

- **命令控制证据。** 带截止时间的请求会将这段时间留给命令入队。如果需要重新查询证据，日志会记录 `BUDGET_EXHAUSTED`。活动恢复时会保留创建批次时记录的判定和写入者。
