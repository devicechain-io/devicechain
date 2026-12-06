---
section: whats-new
---

## en

- **An MQTT capture incident whose deficit keeps growing after it settles is reported, not counted as zero.** In fail-open mode, a capture leader change is estimated from the seconds around it. If capture then stopped storing while keeping its new leader, the deficit rose after the reads that settled the incident, the estimate stayed at its earlier value (often zero), and nothing alerted. A settled incident whose deficit rises above its own upper bound and has not come back down 10 seconds later now ends without an estimate, with the reason `deficit_grew`, and fires `MqttCaptureGapUnestimated`. The reported upper bound is never below a deficit the sampler has read. The accounting still measures loss only around a capture leader change: capture that stops storing with no leader change, or more than 30 seconds after one, is not estimated. With `infrastructure.nats.mqttFailClosed` enabled, QoS 1 ingest avoids this capture gap.

## es

- **Un incidente de captura MQTT cuyo déficit sigue creciendo después de estabilizarse se informa, en lugar de contarse como cero.** En modo fail-open, un cambio de líder de la captura se estima a partir de los segundos que lo rodean. Si después la captura dejaba de almacenar sin perder su nuevo líder, el déficit crecía después de las lecturas que estabilizaron el incidente, la estimación se quedaba en su valor anterior (a menudo cero) y no saltaba ninguna alerta. Ahora, un incidente estabilizado cuyo déficit supera su propio límite superior y no ha vuelto a bajar 10 segundos después termina sin estimación, con el motivo `deficit_grew`, y dispara `MqttCaptureGapUnestimated`. El límite superior informado nunca queda por debajo de un déficit que el muestreador haya leído. La contabilidad sigue midiendo la pérdida solo alrededor de un cambio de líder de la captura: si la captura deja de almacenar sin cambio de líder, o más de 30 segundos después de uno, no se estima. Con `infrastructure.nats.mqttFailClosed` activado, la ingesta QoS 1 evita esta brecha de captura.

## zh-CN

- **稳定后缺口仍持续增大的 MQTT 捕获事件现在会被报告，而不是按零计入。** 在 fail-open 模式下，捕获主节点变更是根据其前后几秒来估算的。如果此后捕获在保持新主节点的情况下停止存储，缺口会在使该事件稳定的读取之后增大，估算却停留在先前的值（通常为零），也不会触发任何告警。现在，已稳定的事件如果缺口超出其自身上界且 10 秒后仍未回落，将以未估算结束，原因为 `deficit_grew`，并触发 `MqttCaptureGapUnestimated`。报告的上界绝不会低于采样器读到过的缺口。该统计仍然只测量捕获主节点变更前后的丢失：没有主节点变更时捕获停止存储，或在变更 30 秒之后才停止，都不会被估算。启用 `infrastructure.nats.mqttFailClosed` 后，QoS 1 接入可避免这种捕获缺口。
