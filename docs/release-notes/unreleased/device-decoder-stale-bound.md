---
section: whats-new
---

## en

- **A device's remembered decoder plan is never served past its staleness bound.** When
  device-management cannot be asked, event sources keep serving a device's last authenticated
  decoder plan for a bounded time. A plan that crossed that bound while device-management was
  being asked was still served; the bound is now judged when the answer is given.

## es

- **El plan de decodificación recordado de un dispositivo nunca se sirve pasado su límite de
  antigüedad.** Cuando no se puede consultar a device-management, las fuentes de eventos siguen
  sirviendo el último plan de decodificación autenticado de un dispositivo durante un tiempo
  limitado. Un plan que cruzaba ese límite mientras se consultaba a device-management se seguía
  sirviendo; ahora el límite se evalúa en el momento de responder.

## zh-CN

- **设备缓存的解码计划不会在超过陈旧上限后继续提供。** 当无法询问 device-management 时，事件源会在
  有限时间内继续提供设备最后一次经过认证的解码计划。此前，在询问 device-management 期间越过该上限的
  计划仍会被提供；现在该上限在给出答复时判定。
