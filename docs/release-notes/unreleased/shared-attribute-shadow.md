---
section: whats-new
---

## en

- **SHARED attribute writes are judged in SHADOW.** A direct write to a device's SHARED attributes is now recorded with the verdict control admission gives it (`ADMITTED`, or `MANUAL_OVER_HOLD` when a person writes over another person's hold) instead of `UNKNOWN`. The write waits at most 100 ms for the control read that starts with it; when the read is late, the verdict stays `UNKNOWN` with the reason `TIMEOUT`. Writes still proceed in every case.

## es

- **Las escrituras de atributos SHARED se evalúan en SHADOW.** Una escritura directa en los atributos SHARED de un dispositivo ahora se registra con el veredicto que le da la admisión de control (`ADMITTED`, o `MANUAL_OVER_HOLD` cuando una persona escribe sobre la retención de otra persona) en lugar de `UNKNOWN`. La escritura espera como máximo 100 ms a la lectura de control que se inicia con ella; si la lectura llega tarde, el veredicto queda en `UNKNOWN` con el motivo `TIMEOUT`. Las escrituras siguen adelante en todos los casos.

## zh-CN

- **SHARED 属性写入在 SHADOW 模式下得到判定。** 对设备 SHARED 属性的直接写入现在会记录控制准入给出的判定（`ADMITTED`，或者当某人在他人的暂停控制之上写入时记录 `MANUAL_OVER_HOLD`），而不再是 `UNKNOWN`。写入最多等待 100 毫秒，等待随其启动的控制读取；读取超时时，判定保持为 `UNKNOWN`，原因为 `TIMEOUT`。在任何情况下写入都会继续。
