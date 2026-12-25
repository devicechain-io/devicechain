---
section: before-upgrade
order: 72
---

## en

- **.NET and Unity SDKs: readings older than about a year.** `EmitMeasurementsAsync` and `EmitLocationAsync` now throw `ArgumentOutOfRangeException` when `occurredTime` is more than 365 days and 23 hours in the past, before anything is sent. The platform refuses readings older than 366 days. Before, MQTT could confirm such a reading that the platform then discarded. If your app uploads old readings, handle the exception before you update the SDK.

## es

- **SDK de .NET y Unity: lecturas de hace más de un año, aproximadamente.** `EmitMeasurementsAsync` y `EmitLocationAsync` lanzan ahora `ArgumentOutOfRangeException` cuando `occurredTime` tiene más de 365 días y 23 horas de antigüedad, antes de enviar nada. La plataforma rechaza las lecturas de más de 366 días. Antes, MQTT podía confirmar una lectura así que la plataforma descartaba después. Si tu aplicación sube lecturas antiguas, controla la excepción antes de actualizar el SDK.

## zh-CN

- **.NET 和 Unity SDK：早于约一年的读数。** 当 `occurredTime` 早于当前时间超过 365 天 23 小时时，`EmitMeasurementsAsync` 和 `EmitLocationAsync` 现在会在发送之前抛出 `ArgumentOutOfRangeException`。平台会拒绝超过 366 天的读数。此前，MQTT 可能会确认这类读数，而平台随后将其丢弃。如果应用会上传旧读数，请在更新 SDK 之前处理该异常。
