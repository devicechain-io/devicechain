---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **Fail-open MQTT capture accounting no longer goes quiet when it cannot estimate.** A capture leader change whose recovery never settles, which happens most often on an overloaded broker, used to end with no estimate and no alert. It now raises the new `MqttCaptureGapUnestimated` warning, is shown on the Ingest dashboard as an incident without an estimate, and exports `devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds` and, when a read after the change was usable, the deficit it saw in `devicechain_eventsources_mqtt_capture_gap_unestimated_observed_sequences`. Recovery also tolerates the capture lag wandering as much as it did before the change, so fewer incidents end that way. A settled incident keeps narrowing for 30 seconds while a newly elected leader applies the writes it had in flight; `devicechain_eventsources_mqtt_capture_gap_estimated_total` and `MqttCaptureGapSuspected` now follow its final lower bound, about 30 seconds after the change.

## es

- **La contabilidad de captura MQTT en modo fail-open ya no calla cuando no puede estimar.** Un cambio de líder de captura cuya recuperación nunca se estabiliza, lo más habitual con un broker sobrecargado, terminaba sin estimación y sin alerta. Ahora dispara la nueva alerta `MqttCaptureGapUnestimated`, aparece en el panel Ingest como un incidente sin estimación y exporta `devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds` y, cuando alguna lectura posterior al cambio era utilizable, el déficit observado en `devicechain_eventsources_mqtt_capture_gap_unestimated_observed_sequences`. La recuperación también tolera que el retardo de captura oscile tanto como antes del cambio, así que menos incidentes terminan así. Un incidente estabilizado sigue afinándose durante 30 segundos mientras un líder recién elegido aplica las escrituras que tenía en curso; `devicechain_eventsources_mqtt_capture_gap_estimated_total` y `MqttCaptureGapSuspected` siguen ahora su límite inferior final, unos 30 segundos después del cambio.

## zh-CN

- **故障开放模式下的 MQTT 捕获计量在无法估算时不再静默。** 捕获流主节点变更后若恢复始终无法稳定（最常见于代理过载时），过去会在没有估算、也没有告警的情况下结束。现在会触发新的 `MqttCaptureGapUnestimated` 告警，在 Ingest 仪表板上显示为没有估算的事件，并导出 `devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds`；如果变更后有可用的读取，还会在 `devicechain_eventsources_mqtt_capture_gap_unestimated_observed_sequences` 中导出观测到的缺口。恢复判断现在也能容忍捕获延迟像变更前那样波动，因此以这种方式结束的事件会更少。事件稳定后，在新选出的主节点应用其尚未完成的写入期间还会继续收窄 30 秒；`devicechain_eventsources_mqtt_capture_gap_estimated_total` 和 `MqttCaptureGapSuspected` 现在采用最终下界，大约在变更后 30 秒更新。
