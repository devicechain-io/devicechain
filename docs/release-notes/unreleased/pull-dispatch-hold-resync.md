---
section: whats-new
---

## en

- **A pulled command under a standing hold is recorded as a refusal even while other control evidence changes.** When a device pulled a command while a hold was in force and command delivery received newer control evidence during that claim, the dispatch was sometimes journalled `WOULD_DEFER` / `FLOOR_STALE`. It is now journalled `WOULD_REFUSE` / `CONTROL_HOLD` when the evidence command delivery already holds still proves the hold at the moment of the claim. This fallback applies only when the control evidence's revision changed during the claim; a claim without a hold, or with evidence that is out of date, is still journalled `WOULD_DEFER` / `FLOOR_STALE`, and other cases can be journalled `FLOOR_UNINITIALIZED` or `VERDICT_EXPIRED` or take the current decision. No extra evidence is read.

## es

- **Un comando recogido por el dispositivo bajo una retención vigente se registra como rechazo aunque cambie otra evidencia de control.** Cuando un dispositivo recogía un comando mientras una retención estaba vigente y la entrega de comandos recibía evidencia de control más reciente durante esa reclamación, el despacho a veces se registraba como `WOULD_DEFER` / `FLOOR_STALE`. Ahora se registra como `WOULD_REFUSE` / `CONTROL_HOLD` cuando la evidencia que la entrega de comandos ya tiene sigue demostrando la retención en el momento de la reclamación. Esta alternativa solo se aplica cuando la revisión de la evidencia de control cambió durante la reclamación; una reclamación sin retención, o con evidencia desactualizada, se sigue registrando como `WOULD_DEFER` / `FLOOR_STALE`, y otros casos pueden registrarse como `FLOOR_UNINITIALIZED` o `VERDICT_EXPIRED` o tomar la decisión vigente. No se lee evidencia adicional.

## zh-CN

- **在仍然有效的保持下由设备拉取的命令，即使其他控制证据发生变化，也会记录为拒绝。** 此前，当设备在保持有效期间拉取命令、而命令投递在该次声明期间收到了更新的控制证据时，这次派发有时会被记录为 `WOULD_DEFER` / `FLOOR_STALE`。现在，只要命令投递已持有的证据仍能证明声明时刻保持有效，就会记录为 `WOULD_REFUSE` / `CONTROL_HOLD`。该回退仅适用于控制证据的修订在声明期间发生变化的情况；没有保持的声明，或证据已过时的声明，仍记录为 `WOULD_DEFER` / `FLOOR_STALE`，其他情况可能记录为 `FLOOR_UNINITIALIZED` 或 `VERDICT_EXPIRED`，或采用当前决定。不会额外读取证据。
