---
section: before-upgrade
---

## en

- **Stale telemetry in the .NET and Unity SDKs.** `EmitMeasurementsAsync` and `EmitLocationAsync` now throw `ArgumentOutOfRangeException` for `occurredTime` more than 365 days and 23 hours before the SDK's UTC clock, before sending over HTTP or MQTT. Previously, MQTT could acknowledge readings the platform would later discard, and HTTP could return 400. The SDK now leaves a one-hour margin before the platform's 366-day limit.

## es

- **Telemetría antigua en los SDK de .NET y Unity.** `EmitMeasurementsAsync` y `EmitLocationAsync` ahora lanzan `ArgumentOutOfRangeException` si `occurredTime` es más de 365 días y 23 horas anterior a la hora UTC del SDK, antes de enviar por HTTP o MQTT. Antes, MQTT podía confirmar lecturas que la plataforma descartaba más tarde y HTTP podía devolver un 400. El SDK ahora deja una hora de margen respecto al límite de 366 días de la plataforma.

## zh-CN

- **.NET 和 Unity SDK 中的过期遥测。** 如果 `occurredTime` 比 SDK 的 UTC 时钟早超过 365 天 23 小时，`EmitMeasurementsAsync` 和 `EmitLocationAsync` 现在会在通过 HTTP 或 MQTT 发送前抛出 `ArgumentOutOfRangeException`。此前，MQTT 可能会确认平台随后丢弃的读数，而 HTTP 可能返回 400。SDK 现在相对于平台的 366 天期限预留一小时余量。
