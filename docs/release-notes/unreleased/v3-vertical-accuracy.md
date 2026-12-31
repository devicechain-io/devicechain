---
section: whats-new
---

## en

- **The error of a reported height.** A `Location` event can now carry `verticalAccuracy`, the error of `elevation` in metres. `latestLocations` returns it; the location history does not keep it. It is a string from 0 to 99999999; any other value counts as not reported, and the position is stored as before. See [Location](../guides/connecting-a-device.md#location).

## es

- **El margen de error de la altura enviada.** Un evento `Location` ya puede incluir `verticalAccuracy`, el margen de error de `elevation` en metros. `latestLocations` lo devuelve; el historial de ubicaciones no lo guarda. Es un string de 0 a 99999999; cualquier otro valor cuenta como no enviado, y la posición se guarda como antes. Consulta [Location](../guides/connecting-a-device.md#location).

## zh-CN

- **上报高度的误差。** `Location` 事件现在可以携带 `verticalAccuracy`，即 `elevation` 的误差（米）。`latestLocations` 会返回该值，位置历史不保存它。它是 0 到 99999999 之间的字符串；其他任何值视为未上报，位置照常保存。参见[位置](../guides/connecting-a-device.md#location)。
