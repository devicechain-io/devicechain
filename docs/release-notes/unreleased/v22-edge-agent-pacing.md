---
section: whats-new
---

## en

- **Edge agents with `uplink.retireOn: accept` work off a backlog without stalling.** In v2.1, when the platform refused a device's events because the tenant was over its ingest ceiling, the agent kept sending at full speed and offered each refused event again after 30 seconds, so one busy device could hold up the others. The agent now slows down for that device only, and speeds up again as its events are accepted. It also no longer keeps whole events in memory while it waits for an answer. The agent retries refused events. If the spool fills, it still drops the oldest events first. No configuration change is needed. Agents with the default `puback` work as before.

## es

- **Los agentes de borde con `uplink.retireOn: accept` envían los eventos pendientes sin atascarse.** En la v2.1, cuando la plataforma rechazaba eventos de un dispositivo porque el inquilino superaba su techo de ingesta, el agente seguía enviando a toda velocidad y volvía a ofrecer cada evento rechazado a los 30 segundos, de modo que un dispositivo muy activo podía retrasar a los demás. Ahora el agente reduce el ritmo solo para ese dispositivo y lo vuelve a aumentar a medida que se aceptan sus eventos. Además, ya no guarda los eventos completos en memoria mientras espera una respuesta. El agente vuelve a intentar el envío de los eventos rechazados. Si se llena la cola en disco, se siguen descartando primero los eventos más antiguos. No tienes que cambiar nada. Los agentes con el valor predeterminado `puback` funcionan como antes.

## zh-CN

- **使用 `uplink.retireOn: accept` 的边缘代理发送积压事件时不再停滞。** 在 v2.1 中，如果租户超出接入上限而平台拒绝了某台设备的事件，代理仍会全速发送，并在 30 秒后重新发送每个被拒绝的事件，因此一台繁忙的设备可能拖慢其他设备。现在代理只对该设备降低发送速度，并随着其事件被接受而重新加快。等待答复时，代理也不再在内存中保留完整的事件。代理会重试发送被拒绝的事件。磁盘队列满时，仍会先丢弃最早的事件。无需更改配置。使用默认值 `puback` 的代理与以前一样工作。
