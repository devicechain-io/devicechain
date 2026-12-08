---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **MQTT capture loss alerts tolerate isolated in-bounds reads.** A settled incident that meets this test is now recorded with reason `deficit_grew` and counts toward `MqttCaptureGapUnestimated` (the reason is on the incident metric; the alert reads the aggregate counter) when the latest read and at least two-thirds of reads in a window spanning at least 10 seconds put the deficit above the recovery upper bound plus tolerance. A read back within bounds stops the incident from being confirmed at that sample, and the same incident can still qualify on a later read; a rise that drains remains covered by the estimate.

## es

- **Las alertas de pérdida de captura MQTT toleran lecturas aisladas dentro del límite.** Un incidente estabilizado que cumple esta condición se registra ahora con el motivo `deficit_grew` y cuenta para `MqttCaptureGapUnestimated` (el motivo figura en la métrica del incidente; la alerta lee el contador agregado) si la última lectura y al menos dos tercios de las lecturas de una ventana de al menos 10 segundos sitúan el déficit por encima del límite superior de recuperación más la tolerancia. Una lectura dentro del límite impide confirmar el incidente en esa muestra, y el mismo incidente aún puede cumplir la condición en una lectura posterior; un aumento que se drena sigue cubierto por la estimación.

## zh-CN

- **MQTT 捕获丢失告警允许个别读数落在界限内。** 对于已稳定的事件，如果在覆盖至少 10 秒的窗口内，最新一次读取和至少三分之二的读取显示缺口超过恢复阶段的上界与容差之和，该事件现在会以原因 `deficit_grew` 记录，并计入 `MqttCaptureGapUnestimated`（原因记录在事件指标上，告警读取的是汇总计数器）。落在界限内的读取会使该事件在该次采样时无法被确认，同一事件仍可能在之后的读取中满足条件；回落的缺口仍由估算涵盖。
