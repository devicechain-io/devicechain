---
section: whats-new
---

## en

- **An MQTT capture incident whose recovery evidence is unusable reports itself as unestimated, instead of settling at zero.** In fail-open mode, a capture leader change is estimated against a checkpoint read before it. On an overloaded broker capture can be far behind when that checkpoint is read, and the reads after the change then put the deficit below the checkpoint, as if capture had stored more than the MQTT store accepted. Such an incident used to settle at an estimate of zero and alert on nothing, even when acknowledged events had been lost. A read after the change that puts the deficit further below the checkpoint than the capture lag had wandered before it is now treated as unusable: the incident ends without an estimate, with the reason `recovery_unusable`, and fires `MqttCaptureGapUnestimated`. The accounting still measures loss only around a capture leader change: capture that stops storing with no leader change, or more than 30 seconds after one, is not estimated. With `infrastructure.nats.mqttFailClosed` enabled, QoS 1 ingest avoids this capture gap.

## es

- **Un incidente de captura MQTT cuya evidencia de recuperación no es utilizable se informa como no estimado, en lugar de cerrarse en cero.** En modo fail-open, un cambio de líder de la captura se estima frente a un punto de control leído antes de él. Con el broker sobrecargado, la captura puede ir muy retrasada cuando se lee ese punto de control, y las lecturas posteriores al cambio sitúan entonces el déficit por debajo del punto de control, como si la captura hubiera almacenado más de lo que aceptó el almacén MQTT. Un incidente así se cerraba con una estimación de cero y no disparaba ninguna alerta, aunque se hubieran perdido eventos confirmados. Ahora, una lectura posterior al cambio que sitúa el déficit por debajo del punto de control en más de lo que había oscilado antes el retraso de la captura se considera no utilizable: el incidente termina sin estimación, con el motivo `recovery_unusable`, y dispara `MqttCaptureGapUnestimated`. La contabilidad sigue midiendo la pérdida solo alrededor de un cambio de líder de la captura: si la captura deja de almacenar sin cambio de líder, o más de 30 segundos después de uno, no se estima. Con `infrastructure.nats.mqttFailClosed` activado, la ingesta QoS 1 evita esta brecha de captura.

## zh-CN

- **恢复证据不可用的 MQTT 捕获事件现在报告为未估算，而不是记为零。** 在 fail-open 模式下，捕获主节点变更是相对于变更前读取的检查点来估算的。代理过载时，读取该检查点时捕获可能已严重落后，变更之后的读取便会使缺口低于检查点，就好像捕获存储的消息比 MQTT 存储接受的还多。此前这种事件会以零估算结束且不触发任何告警，即使已确认的事件确实丢失了。现在，变更之后的读取如果使缺口低于检查点，且低出的幅度超过了捕获延迟此前的波动范围，就被视为不可用：该事件以未估算结束，原因为 `recovery_unusable`，并触发 `MqttCaptureGapUnestimated`。该统计仍然只测量捕获主节点变更前后的丢失：没有主节点变更时捕获停止存储，或在变更 30 秒之后才停止，都不会被估算。启用 `infrastructure.nats.mqttFailClosed` 后，QoS 1 接入可避免这种捕获缺口。
