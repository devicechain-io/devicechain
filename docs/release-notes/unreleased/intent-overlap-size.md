---
section: whats-new
---

## en

- **Intent overlap size (Preview).** An `OVERLAPPING_INTENT` publish refusal now names the other intent and reports how many devices belong to both frozen targets, counted from the desired record. Counts stop at 1,000 devices and say **at least 1,000** when that cap is reached. During a rolling upgrade, an older device-management pod can leave the size **unknown**; the overlap still refuses publication. These counts describe desired-record membership, not device-reported state.

## es

- **Tamaño del solapamiento de intenciones (Preview).** El rechazo de publicación `OVERLAPPING_INTENT` ahora identifica la otra intención e indica cuántos dispositivos pertenecen a ambos destinos congelados, contados a partir del registro deseado. El recuento se limita a 1.000 dispositivos e indica **al menos 1.000** al alcanzar ese límite. Durante una actualización gradual, un pod antiguo de device-management puede dejar el tamaño **desconocido**; el solapamiento sigue impidiendo la publicación. Estos recuentos describen la pertenencia según el registro deseado, no el estado informado por los dispositivos.

## zh-CN

- **意图重叠数量（Preview）。** 发布被 `OVERLAPPING_INTENT` 拒绝时，现在会标明另一个意图，并根据期望记录报告同时属于两个冻结目标的设备数量。计数上限为 1,000 台，达到上限时显示**至少 1,000 台**。滚动升级期间，旧版 device-management Pod 可能使数量显示为**未知**；重叠仍会阻止发布。这些计数表示期望记录中的成员关系，并非设备上报的状态。
