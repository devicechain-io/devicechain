---
section: whats-new
---

## en

- **A capture-gap estimate survives a sampler handover.** When the fail-open MQTT capture sampler changed hands while a settled estimate was still narrowing, and the successor's first read came more than 20 seconds after its predecessor's last (possible with the 30-second sampler lease), the narrowing estimate was dropped: `devicechain_eventsources_mqtt_capture_gap_estimated_total` never counted it. It now keeps narrowing and is counted. The handover window itself is still reported as an unestimated incident (`advisory_interrupted`) and still fires `MqttCaptureGapUnestimated`, since a capture leader change inside it cannot be ruled out. The same applies when a second election measured together with a narrowing estimate ends without an estimate.

## es

- **Una estimación de hueco de captura sobrevive a un relevo del muestreador.** Cuando el muestreador de captura MQTT en modo fail-open cambiaba de manos mientras una estimación ya cerrada todavía se afinaba, y la primera lectura del sucesor llegaba más de 20 segundos después de la última de su predecesor (posible con la concesión de 30 segundos del muestreador), la estimación que se afinaba se descartaba: `devicechain_eventsources_mqtt_capture_gap_estimated_total` nunca la contaba. Ahora sigue afinándose y se cuenta. El intervalo del relevo se sigue informando como un incidente sin estimación (`advisory_interrupted`) y sigue disparando `MqttCaptureGapUnestimated`, porque no se puede descartar un cambio de líder de captura dentro de él. Lo mismo ocurre cuando una segunda elección, medida junto con una estimación que se afina, termina sin estimación.

## zh-CN

- **捕获缺口估算在采样器交接后得以保留。** 当 fail-open MQTT 捕获采样器在一个已确定的估算仍在收窄时发生交接，且继任者的首次读取比前任的最后一次读取晚 20 秒以上（在采样器 30 秒租约下可能发生）时，正在收窄的估算会被丢弃：`devicechain_eventsources_mqtt_capture_gap_estimated_total` 从未计入它。现在它会继续收窄并被计入。交接期间的时间段本身仍报告为未估算事件（`advisory_interrupted`），并仍会触发 `MqttCaptureGapUnestimated`，因为无法排除其间发生了捕获领导者变更。与正在收窄的估算一起测量的第二次选举在没有估算的情况下结束时，也同样如此。
