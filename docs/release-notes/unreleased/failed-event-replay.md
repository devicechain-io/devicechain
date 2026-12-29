---
section: whats-new
order: 110
---

## en

- **Failed events can be replayed (Preview, off by default).** Correct the cause, then write the failed events to history from **Ingest failures** in the Console or with `dcctl events failed replay`. Each event is stored once; alarms, commands and the last known state do not change. Switch it on with `dcctl upgrade <provider> <instance> --failed-event-replay`, which stops `device-management` and `event-management` for about 1 to 2 minutes. Only events that fail after the switch can be replayed. Events from gateways and integrations, and connect and disconnect events, cannot. See [Failed-event replay](../user-guide/ingest-failures.md#replay). While replay is on, each raw payload that goes through a payload decoder adds a small row to the event store, kept for about 80 days. If an instance still has the setting in its configuration document while replay is off, `devicechain_eventmanagement_failed_event_replay_unavailable` and `devicechain_devicemanagement_failed_event_replay_unavailable` now carry `reason="not_switched_on"` instead of `not_available_in_this_release`.

## es

- **Los eventos fallidos se pueden reproducir (vista previa, desactivado de forma predeterminada).** Corrige la causa y escribe los eventos fallidos en el historial desde **Fallos de ingesta** en la consola o con `dcctl events failed replay`. Cada evento se guarda una sola vez; las alarmas, los comandos y el último estado conocido no cambian. Actívalo con `dcctl upgrade <provider> <instance> --failed-event-replay`, que detiene `device-management` y `event-management` durante 1 o 2 minutos aproximadamente. Solo se pueden reproducir los eventos que fallen después de la activación. No se pueden reproducir los eventos de pasarelas e integraciones ni los de conexión y desconexión. Consulta [Reproducción de eventos fallidos](../user-guide/ingest-failures.md#replay). Mientras está activa, cada payload sin procesar que pasa por un decodificador añade una pequeña fila al almacén de eventos, que se conserva unos 80 días. Si una instancia conserva el ajuste en su documento de configuración con la reproducción desactivada, `devicechain_eventmanagement_failed_event_replay_unavailable` y `devicechain_devicemanagement_failed_event_replay_unavailable` llevan ahora `reason="not_switched_on"` en lugar de `not_available_in_this_release`.

## zh-CN

- **可以重放失败事件（预览，默认关闭）。** 修正原因后，可在控制台的**摄取失败**页面或使用 `dcctl events failed replay` 将失败事件写入历史记录。每个事件只存储一次；告警、命令和最后已知状态不会改变。使用 `dcctl upgrade <provider> <instance> --failed-event-replay` 启用，此操作会让 `device-management` 和 `event-management` 停止约 1 到 2 分钟。只有启用之后失败的事件才能重放。来自网关和集成的事件以及连接和断开事件无法重放。请参阅[失败事件重放](../user-guide/ingest-failures.md#replay)。重放开启期间，每个经过解码器的原始载荷会在事件存储中增加一个小行，保留约 80 天。如果实例的配置文档中仍有该设置而重放处于关闭状态，则 `devicechain_eventmanagement_failed_event_replay_unavailable` 和 `devicechain_devicemanagement_failed_event_replay_unavailable` 现在使用 `reason="not_switched_on"`，不再使用 `not_available_in_this_release`。
