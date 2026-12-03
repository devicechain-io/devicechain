---
section: whats-new
---

## en

- **One intent targets at most 10,000 devices (Preview).** In this release an intent's `ceiling.maxDevices` can be at most 10,000, served as `maxDevicesPerIntent` in the limits `automationInfo` reports. A spec with a larger ceiling is refused `INVALID_SPEC`, and publishing an intent whose group has more than 10,000 members is refused `TARGET_REJECTED` with the `targetCode` extension `TARGET_TOO_LARGE`. To cover a larger fleet, publish several intents over groups of at most 10,000 devices each. A later release raises this limit.

## es

- **Una intención abarca como máximo 10 000 dispositivos (vista previa).** En esta versión, el `ceiling.maxDevices` de una intención puede ser como máximo 10 000, y se publica como `maxDevicesPerIntent` en los límites que informa `automationInfo`. Una especificación con un techo mayor se rechaza con `INVALID_SPEC`, y publicar una intención cuyo grupo tiene más de 10 000 miembros se rechaza con `TARGET_REJECTED` y la extensión `targetCode` `TARGET_TOO_LARGE`. Para cubrir una flota mayor, publica varias intenciones sobre grupos de 10 000 dispositivos como máximo cada uno. Una versión posterior elevará este límite.

## zh-CN

- **单个意图最多针对 10,000 台设备（预览）。** 在本版本中，意图的 `ceiling.maxDevices` 最多为 10,000，并作为 `automationInfo` 报告的限制中的 `maxDevicesPerIntent` 提供。上限更大的规格会以 `INVALID_SPEC` 被拒绝；发布其组成员超过 10,000 的意图会以 `TARGET_REJECTED` 被拒绝，`targetCode` 扩展为 `TARGET_TOO_LARGE`。要覆盖更大的设备群，请针对每个最多 10,000 台设备的组分别发布多个意图。后续版本会提高这一限制。
