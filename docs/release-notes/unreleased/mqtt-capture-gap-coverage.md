---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
section: whats-new
---

## en

- **MQTT capture gap coverage.** One sampler per broker account keeps the pre-election checkpoint through failed reads and resumes an open incident after a lease handover. The existing `devicechain_eventsources_mqtt_capture_gap_estimated_total` counter still counts the conservative lower bound. Ingest uses the separate `devicechain_eventsources_mqtt_capture_gap_incident_sequences` series for the latest committed lower bound, midpoint and upper bound.
- During the v1.12 to v1.13 roll, `MqttCaptureGapSuspected` fires from either the old per-pod counter increases or the committed lower bound. Scope queries to one instance namespace. Use `max(increase(devicechain_eventsources_mqtt_capture_gap_estimated_total[15m]))` as a conservative gap signal during the roll. Multiple pods can report the same incident, so a mixed-version interval has no deduplicated cumulative total. For windows wholly after the roll, use `sum(increase(devicechain_eventsources_mqtt_capture_gap_estimated_total[15m]))` to include increments from successive lease holders. `MqttCaptureAccountingUncovered` warns when event-sources is serving on a clustered broker and fail-open accounting has been uncovered for five minutes.

## es

- **Cobertura de brechas en la captura MQTT.** Un muestreador por cuenta del broker conserva el punto de control anterior a la elección aunque fallen las lecturas y reanuda los incidentes abiertos tras un traspaso de arrendamiento. El contador `devicechain_eventsources_mqtt_capture_gap_estimated_total` sigue contando el límite inferior conservador. Ingest usa la serie independiente `devicechain_eventsources_mqtt_capture_gap_incident_sequences` para mostrar el límite inferior, el punto medio y el límite superior del último incidente registrado.
- Durante la actualización gradual de v1.12 a v1.13, `MqttCaptureGapSuspected` se activa con los incrementos del contador por pod o con el límite inferior registrado. Limita las consultas al namespace de una instancia. Usa `max(increase(devicechain_eventsources_mqtt_capture_gap_estimated_total[15m]))` como señal conservadora durante la actualización. Varios pods pueden informar del mismo incidente, por lo que no hay un total acumulado sin duplicados durante un intervalo con versiones mixtas. Para intervalos íntegramente posteriores a la actualización, usa `sum(increase(devicechain_eventsources_mqtt_capture_gap_estimated_total[15m]))` para incluir los incrementos de los sucesivos titulares del arrendamiento. `MqttCaptureAccountingUncovered` avisa cuando event-sources presta servicio con un broker en clúster y la contabilidad fail-open lleva cinco minutos sin cobertura.

## zh-CN

- **MQTT 捕获缺口覆盖。** 每个代理账户由一个采样器在读取失败时保留选举前的检查点，并在租约移交后恢复尚未结束的事件。现有计数器 `devicechain_eventsources_mqtt_capture_gap_estimated_total` 继续累计保守下界。Ingest 使用独立的 `devicechain_eventsources_mqtt_capture_gap_incident_sequences` 时间序列展示最近一次已提交事件的下界、中点和上界。
- 从 v1.12 滚动升级到 v1.13 期间，旧版 Pod 计数器增加或已提交事件的下界为正均可触发 `MqttCaptureGapSuspected`。请将查询限制在单个实例的命名空间内。升级期间可用 `max(increase(devicechain_eventsources_mqtt_capture_gap_estimated_total[15m]))` 作为保守的缺口信号。多个 Pod 可能上报同一事件，因此混合版本时段无法得到去重后的累计总数。对于完全位于升级之后的时间窗口，使用 `sum(increase(devicechain_eventsources_mqtt_capture_gap_estimated_total[15m]))` 汇总历任租约持有者的计数增量。Event-sources 正通过集群化代理提供服务且故障开放计量连续五分钟失去覆盖时，`MqttCaptureAccountingUncovered` 会发出告警。
