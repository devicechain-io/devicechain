---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **MQTT capture loss alerts tolerate isolated in-bounds reads.** A settled incident can now trigger `MqttCaptureGapUnestimated` with reason `deficit_grew` when the latest read and at least two-thirds of reads in a window spanning at least 10 seconds put the deficit above the recovery upper bound plus tolerance. A rise that drains within that window remains covered by the estimate.

## es

- **Las alertas de pérdida de captura MQTT toleran lecturas aisladas dentro del límite.** Un incidente estabilizado puede activar `MqttCaptureGapUnestimated` con el motivo `deficit_grew` si la última lectura y al menos dos tercios de las lecturas de una ventana de al menos 10 segundos sitúan el déficit por encima del límite superior de recuperación más la tolerancia. Si el déficit vuelve a quedar dentro del límite en ese intervalo, la estimación sigue cubriendo el incidente.

## zh-CN

- **MQTT 捕获丢失告警允许个别读数落在界限内。** 对于已稳定的事件，如果在覆盖至少 10 秒的窗口内，最新一次读取和至少三分之二的读取显示缺口超过恢复阶段的上界与容差之和，就可能触发 `MqttCaptureGapUnestimated` 告警，原因为 `deficit_grew`。如果缺口在这段时间内回落至界限内，估算仍涵盖该事件。
